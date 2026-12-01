// Package projects is the :projects module: a group tree and search to pick the current project.
package projects

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/poller"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/listview"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/table"
	"gitlab.com/yagizkambak/glabby/internal/ui/textfmt"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

const (
	debounceDelay = 300 * time.Millisecond
	minQuery      = 2
	fetchTimeout  = 20 * time.Second
	colGap        = 1
	// chrome: search line, header and count line.
	chromeLines = 3
)

const (
	colName = iota
	colPath
	colActivity
)

func columns() []table.Column {
	return []table.Column{
		colName:     {Title: "NAME", Min: 16, Flex: 2, Priority: 10},
		colPath:     {Title: "PATH", Min: 20, Flex: 3, Priority: 5},
		colActivity: {Title: "LAST ACTIVITY", Min: 13, Priority: 8},
	}
}

// Module is the palette entry for the project picker.
func Module() ui.Module {
	return ui.Module{
		Name: "projects", Alias: "proj", Description: "Project picker",
		New: func(d ui.Deps) ui.View { return newView(d, time.Now) },
	}
}

type rowKind int

const (
	kindRecent rowKind = iota
	kindGroup
	kindProject
	kindPersonal
)

type row struct {
	kind     rowKind
	name     string
	path     string
	activity time.Time
}

// level caches one group's contents (key "" is the root) for the view's lifetime.
type level struct {
	groups           []model.Group
	projects         []model.Project
	gNext, pNext     string
	gLoaded, pLoaded bool
	gBusy, pBusy     bool
	err              error
	sel              int
}

// Messages produced by one-off fetch commands.
type (
	recentMsg struct{ items []string }
	groupsMsg struct {
		parent string
		page   model.Page[model.Group]
		err    error
	}
	projectsMsg struct {
		group string
		page  model.Page[model.Project]
		err   error
		cx    string // context the request was made for (personal level only)
	}
	searchTickMsg struct{ seq int }
	searchMsg     struct {
		query string
		items []model.Project
		err   error
	}
)

// View is the project picker.
type View struct {
	deps     ui.Deps
	now      func() time.Time
	debounce time.Duration
	width    int // body size from ui.ResizeMsg
	height   int

	path   []string // group full paths from the root to the current level
	levels map[string]*level
	recent []string

	me           model.User // the current user, for the personal row
	meOK, meBusy bool

	searching  bool // the search box has focus
	query      string
	searchSeq  int
	searchBusy bool
	results    []model.Project
	searchErr  error
	searchSel  int
}

func newView(d ui.Deps, now func() time.Time) *View {
	v := &View{deps: d, now: now, debounce: debounceDelay, levels: map[string]*level{}}
	v.levels[""] = &level{pLoaded: true}
	return v
}

var (
	_ ui.View          = (*View)(nil)
	_ ui.InputCapturer = (*View)(nil)
)

func (v *View) cwd() string {
	if len(v.path) == 0 {
		return ""
	}
	return v.path[len(v.path)-1]
}

func (v *View) lvl() *level { return v.levels[v.cwd()] }

func (v *View) searchActive() bool { return v.query != "" }

func (v *View) sel() *int {
	if v.searchActive() {
		return &v.searchSel
	}
	return &v.lvl().sel
}

func ctxTimeout() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), fetchTimeout)
}

func (v *View) fetchGroups(parent, page string) tea.Cmd {
	client := v.deps.Client
	return func() tea.Msg {
		ctx, cancel := ctxTimeout()
		defer cancel()
		p, err := client.ListGroups(ctx, parent, page)
		return groupsMsg{parent: parent, page: p, err: err}
	}
}

func (v *View) fetchProjects(group, page string) tea.Cmd {
	if group == personalKey {
		return v.fetchPersonal(page)
	}
	client := v.deps.Client
	return func() tea.Msg {
		ctx, cancel := ctxTimeout()
		defer cancel()
		p, err := client.ListGroupProjects(ctx, group, page)
		return projectsMsg{group: group, page: p, err: err}
	}
}

func (v *View) loadRecent() tea.Cmd {
	rec, name := v.deps.Recent, v.deps.Context.Name
	return func() tea.Msg {
		items, _ := rec.List(name) // an unreadable history only means an empty section
		return recentMsg{items: items}
	}
}

// openLevel starts the first-page fetches of a level that is not cached yet.
func (v *View) openLevel(path string) tea.Cmd {
	if lv, ok := v.levels[path]; ok {
		return v.retry(path, lv)
	}
	if path == personalKey {
		v.levels[path] = &level{gLoaded: true, pBusy: true}
		return v.fetchProjects(path, "")
	}
	lv := &level{gBusy: true, pBusy: path != "", pLoaded: path == ""}
	v.levels[path] = lv
	cmds := []tea.Cmd{v.fetchGroups(path, "")}
	if path != "" {
		cmds = append(cmds, v.fetchProjects(path, ""))
	}
	return tea.Batch(cmds...)
}

// retry refetches what a failed level is missing (first pages, or the next page
// that failed); busy parts are left alone so a repeated key cannot double-fire.
func (v *View) retry(path string, lv *level) tea.Cmd {
	if lv.err == nil {
		return nil
	}
	var cmds []tea.Cmd
	if !lv.gBusy && (!lv.gLoaded || lv.gNext != "") {
		lv.gBusy = true
		cmds = append(cmds, v.fetchGroups(path, lv.gNext))
	}
	if !lv.pBusy && (!lv.pLoaded || lv.pNext != "") {
		lv.pBusy = true
		cmds = append(cmds, v.fetchProjects(path, lv.pNext))
	}
	return tea.Batch(cmds...)
}

// Init loads the recent list and the top-level groups.
func (v *View) Init() tea.Cmd {
	lv := v.levels[""]
	lv.gBusy = true
	return tea.Batch(v.loadRecent(), v.fetchGroups("", ""), v.fetchUser())
}

// Title is the crumb label, e.g. "projects › acme › shop".
func (v *View) Title() string {
	t := "projects"
	if len(v.path) > 0 {
		t += " › " + v.crumb()
	}
	if v.searchActive() {
		t += " › search"
	}
	return t
}

// CapturingInput reports whether the search box has focus.
func (v *View) CapturingInput() bool { return v.searching }

// Hints lists the keys for the hints bar.
func (v *View) Hints() []ui.Hint {
	if v.searching {
		return []ui.Hint{{Key: "enter", Label: "keep"}, {Key: "esc", Label: "clear"}}
	}
	return []ui.Hint{
		{Key: "j/k", Label: "move"},
		{Key: "enter", Label: "open"},
		{Key: "/", Label: "search"},
		{Key: "s", Label: "save default"},
		{Key: "r", Label: "retry"},
	}
}

// Subscriptions is empty: the picker never polls.
func (v *View) Subscriptions() []poller.Job { return nil }

func (v *View) rows() []row {
	if v.searchActive() {
		out := make([]row, 0, len(v.results))
		for _, p := range v.results {
			out = append(out, row{kind: kindProject, name: p.Name, path: p.FullPath, activity: p.LastActivity})
		}
		return out
	}
	var out []row
	if len(v.path) == 0 {
		for _, p := range v.recent {
			out = append(out, row{kind: kindRecent, name: p[strings.LastIndex(p, "/")+1:], path: p})
		}
	}
	if len(v.path) == 0 && v.meOK {
		out = append(out, v.personalRow())
	}
	lv := v.lvl()
	for _, g := range lv.groups {
		out = append(out, row{kind: kindGroup, name: g.Name, path: g.FullPath})
	}
	for _, p := range lv.projects {
		out = append(out, row{kind: kindProject, name: p.Name, path: p.FullPath, activity: p.LastActivity})
	}
	return out
}

func (v *View) clamp() {
	s := v.sel()
	c := listview.Cursor{Sel: *s}
	c.Clamp(len(v.rows()))
	*s = c.Sel
}

// Update handles fetch results, ticks and keys.
func (v *View) Update(msg tea.Msg) (ui.View, tea.Cmd) {
	switch m := msg.(type) {
	case recentMsg:
		v.recent = m.items
	case userMsg:
		v.onUser(m)
	case groupsMsg:
		v.onGroups(m)
	case projectsMsg:
		v.onProjects(m)
	case searchTickMsg:
		if m.seq != v.searchSeq || len([]rune(v.query)) < minQuery {
			return v, nil
		}
		v.searchBusy = true
		return v, v.search(v.query)
	case searchMsg:
		if m.query != v.query { // the query changed or was cleared meanwhile
			return v, nil
		}
		v.searchBusy, v.searchErr = false, m.err
		if m.err == nil {
			v.results, v.searchSel = m.items, 0
		}
	case ui.ResizeMsg:
		v.width, v.height = m.Width, m.Height
	case tea.KeyMsg:
		if v.searching {
			return v, v.searchKey(m)
		}
		return v, v.listKey(m)
	}
	return v, nil
}

// Results are cached under the level they were requested for, so a reply that
// lands after the user moved elsewhere only fills the cache.
func (v *View) onGroups(m groupsMsg) {
	lv := v.levels[m.parent]
	if lv == nil {
		return
	}
	lv.gBusy = false
	if m.err != nil {
		lv.err = m.err
		return
	}
	lv.err, lv.gLoaded, lv.gNext = nil, true, m.page.Next
	if len(lv.projects) > 0 && lv.sel >= len(lv.groups) { // cursor is in the projects: keep it there
		lv.sel += len(m.page.Items)
	}
	lv.groups = append(lv.groups, m.page.Items...)
}

func (v *View) onProjects(m projectsMsg) {
	lv := v.levels[m.group]
	if lv == nil || (m.group == personalKey && m.cx != v.deps.Context.Name) {
		return
	}
	lv.pBusy = false
	if m.err != nil {
		lv.err = m.err
		return
	}
	lv.err, lv.pLoaded, lv.pNext = nil, true, m.page.Next
	lv.projects = append(lv.projects, m.page.Items...)
}

func (v *View) search(q string) tea.Cmd {
	client := v.deps.Client
	return func() tea.Msg {
		ctx, cancel := ctxTimeout()
		defer cancel()
		items, err := client.SearchProjects(ctx, q)
		return searchMsg{query: q, items: items, err: err}
	}
}

func (v *View) clearSearch() {
	v.searching, v.query, v.results, v.searchBusy, v.searchErr, v.searchSel = false, "", nil, false, nil, 0
	v.searchSeq++
}

func (v *View) searchKey(m tea.KeyMsg) tea.Cmd {
	switch m.Type {
	case tea.KeyEsc:
		v.clearSearch()
		return nil
	case tea.KeyEnter:
		v.searching = false
		return nil
	case tea.KeyDown:
		return v.move(1)
	case tea.KeyUp:
		return v.move(-1)
	case tea.KeyBackspace:
		if r := []rune(v.query); len(r) > 0 {
			v.query = string(r[:len(r)-1])
		}
	case tea.KeySpace:
		v.query += " "
	case tea.KeyRunes:
		v.query += textsafe.Typed(m.Runes)
	default:
		return nil
	}
	v.searchSeq++
	v.searchSel, v.searchBusy = 0, false
	if len([]rune(v.query)) < minQuery {
		v.results = nil
		return nil
	}
	seq := v.searchSeq
	return tea.Tick(v.debounce, func(time.Time) tea.Msg { return searchTickMsg{seq: seq} })
}

func (v *View) listKey(m tea.KeyMsg) tea.Cmd {
	key := m.String()
	if c := (listview.Cursor{Sel: *v.sel()}); c.Move(key, len(v.rows()), 0) {
		*v.sel() = c.Sel
		if key == "g" || key == "home" {
			return nil
		}
		return v.maybeLoadMore()
	}
	switch key {
	case "/":
		v.searching = true
		if !v.searchActive() {
			v.searchSel = 0
		}
	case "esc":
		switch {
		case v.searchActive():
			v.clearSearch()
		case len(v.path) > 0:
			v.path = v.path[:len(v.path)-1]
		}
	case "r":
		if !v.searchActive() {
			return tea.Batch(v.retry(v.cwd(), v.lvl()), v.retryUser())
		}
	case "enter":
		return v.open()
	case "s":
		return v.saveDefault()
	}
	return nil
}

func (v *View) move(d int) tea.Cmd {
	s := v.sel()
	*s += d
	v.clamp()
	return v.maybeLoadMore()
}

// maybeLoadMore fetches the next page when the cursor sits on the last loaded
// row; the busy flags keep a held key from firing the same fetch twice.
func (v *View) maybeLoadMore() tea.Cmd {
	if v.searchActive() {
		return nil
	}
	rows := v.rows()
	if len(rows) == 0 || *v.sel() < len(rows)-1 {
		return nil
	}
	lv, path := v.lvl(), v.cwd()
	// Projects come last, so they load first once the cursor is on one; groups
	// go before projects otherwise.
	canProjects := lv.pNext != "" && !lv.pBusy
	canGroups := lv.gNext != "" && !lv.gBusy
	switch {
	case canProjects && (rows[len(rows)-1].kind == kindProject || !canGroups):
		lv.pBusy = true
		return v.fetchProjects(path, lv.pNext)
	case canGroups:
		lv.gBusy = true
		return v.fetchGroups(path, lv.gNext)
	}
	return nil
}

func (v *View) selected() (row, bool) {
	rows := v.rows()
	i := *v.sel()
	if i < 0 || i >= len(rows) {
		return row{}, false
	}
	return rows[i], true
}

func (v *View) open() tea.Cmd {
	r, ok := v.selected()
	if !ok {
		return nil
	}
	if r.kind == kindPersonal {
		r.path = personalKey
	}
	if r.kind == kindGroup || r.kind == kindPersonal {
		v.path = append(v.path, r.path)
		return v.openLevel(r.path)
	}
	project := r.path
	return func() tea.Msg { return ui.SwitchProjectMsg{Project: project} }
}

// saveDefault stores the selected project as the context's default project.
func (v *View) saveDefault() tea.Cmd {
	r, ok := v.selected()
	if !ok || r.kind == kindGroup || r.kind == kindPersonal {
		return func() tea.Msg { return ui.ToastMsg{Text: "select a project to save"} }
	}
	cfgPath, cx, project := v.deps.ConfigPath, v.deps.Context, r.path
	return func() tea.Msg {
		if cfgPath == "" {
			return ui.ToastMsg{Text: "no config file to save to"}
		}
		err := config.Update(cfgPath, func(cfg *config.Config) error {
			c := cx
			if saved, gerr := cfg.Get(cx.Name); gerr == nil {
				c = saved
			}
			c.Project = project
			cfg.Upsert(c)
			return nil
		})
		if err != nil {
			return ui.ToastMsg{Text: ui.ErrText(err)}
		}
		return ui.ToastMsg{Text: "saved as default for " + cx.Name}
	}
}

func (v *View) cells(r row, bg func(lipgloss.Style) lipgloss.Style) []string {
	plain := bg(lipgloss.NewStyle())
	cells := make([]string, 3)
	r.name, r.path = textsafe.Ident(r.name), textsafe.Ident(r.path) // recent entries come from a local file
	switch r.kind {
	case kindGroup:
		cells[colName] = bg(theme.Accent).Render("▸ " + r.name + "/")
	case kindPersonal:
		cells[colName] = bg(theme.Accent).Render("▸ " + r.name)
	case kindRecent:
		cells[colName] = plain.Render("↺ " + r.name)
	default:
		cells[colName] = plain.Render(r.name)
	}
	cells[colPath] = bg(theme.Dim).Render(r.path)
	if r.kind == kindProject {
		cells[colActivity] = bg(theme.Dim).Render(textfmt.Ago(v.now(), r.activity, "-", true))
	}
	return cells
}

func (v *View) row(r row, selected bool, l table.Layout) string {
	bg, marker := listview.RowStyle(selected)
	return bg(theme.Accent).Render(marker) + l.RowStyled(v.cells(r, bg), colGap, bg(lipgloss.NewStyle()))
}

func (v *View) topLine(width int) string {
	switch {
	case v.searching:
		return textfmt.Fit(theme.Accent.Render("/ ")+textsafe.Text(v.query)+theme.Accent.Render("█"), width)
	case v.searchActive():
		return textfmt.Fit(theme.Dim.Render("search: "+textsafe.Text(v.query)+"   esc clears"), width)
	}
	return textfmt.Fit(theme.Dim.Render("pick a project   enter open · / search all · s save as default"), width)
}

// emptyText explains an empty list; "" means there are rows.
func (v *View) emptyText() string {
	if v.searchActive() {
		switch {
		case len([]rune(v.query)) < minQuery:
			return "type at least 2 characters"
		case v.searchErr != nil:
			return "search failed: " + ui.ErrText(v.searchErr)
		case v.searchBusy || v.results == nil:
			return "searching…"
		}
		return "no projects match " + textsafe.Text(v.query)
	}
	lv := v.lvl()
	switch {
	case lv.err != nil && !lv.gLoaded:
		return "could not load: " + ui.ErrText(lv.err)
	case lv.err != nil && !lv.pLoaded:
		return "could not load: " + ui.ErrText(lv.err)
	case !lv.gLoaded || !lv.pLoaded:
		return "loading…"
	case v.cwd() == personalKey:
		return "no projects in your personal namespace"
	case len(v.path) == 0:
		return "no groups found; press / to search all projects"
	}
	return "nothing here"
}

// View renders the search line, the table and the count line.
func (v *View) View(width, height int) string {
	cols := columns()
	layout := table.Compute(cols, max(width-listview.MarkerWidth, 0), colGap)
	lines := []string{v.topLine(width), listview.Header(layout, cols, width)}

	rows := v.rows()
	// The picker has no loading state of its own: emptyText words every empty case.
	lines = append(lines, listview.Body(listview.Spec{
		Loaded: true, Empty: v.emptyText(), Total: len(rows), N: len(rows),
		Rows: max(height-chromeLines, 0), Sel: *v.sel(),
		Row: func(i int, sel bool) string { return v.row(rows[i], sel, layout) },
	}, width)...)
	lines = append(lines, theme.Dim.Render(ansi.Truncate(fmt.Sprintf("%d rows", len(rows)), width, "…")))
	if len(lines) > height {
		lines = lines[:max(height, 0)]
	}
	return strings.Join(lines, "\n")
}

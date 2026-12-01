// Package environments is the :env module: the project's environments with a
// deployment dock, approvals, rollback and stop.
package environments

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/gitlab"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/poller"
	"gitlab.com/yagizkambak/glabby/internal/telemetry"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/chip"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/form"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/listview"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/modal"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/table"
	"gitlab.com/yagizkambak/glabby/internal/ui/textfmt"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
	"gitlab.com/yagizkambak/glabby/internal/ui/views/joblog"
)

const (
	listInterval   = 15 * time.Second
	deployTTL      = 60 * time.Second // per-environment deployment cache
	deployLimit    = 5                // deployments shown in the dock
	requestTimeout = 30 * time.Second

	colGap = 1

	// Dock geometry. The two boxes sit side by side from sideBySideMin columns.
	sideBySideMin = 118
	approvalBoxW  = 51
	leftBoxH      = 2 + deployLimit // borders + deployment rows
	rightBoxH     = 6               // borders + 4 approval rows
	chromeLines   = 3               // filter line, header, blank line
	minListRows   = 3

	// Dock row cells: "▌ " marker, #iid, status, ref+sha, age, then the note.
	iidW, statusW, ageW = 5, 10, 3
	dockFixedW          = 2 + iidW + 1 + statusW + 1 + 1 + ageW + 1
	minRefW, maxRefW    = 13, 30
	minBoxTitleW        = 10

	stateAll       = "all"
	stateAvailable = "available"
	stateStopped   = "stopped"

	statusBlocked = "blocked"
	statusSuccess = "success"
)

// Column indexes into columns().
const (
	colName = iota
	colTier
	colState
	colLast
	colRef
	colBy
	colWhen
	colApproval
)

// columns sizes the table. At 118 columns ENVIRONMENT takes the spare width
// (about 26) and the other cells stay at their minimum. TIER and BY are
// dropped first on narrow terminals.
func columns() []table.Column {
	return []table.Column{
		colName:     {Title: "ENVIRONMENT", Min: 12, Max: 48, Flex: 20, Priority: 10},
		colTier:     {Title: "TIER", Min: 12, Priority: 3},
		colState:    {Title: "STATE", Min: 13, Priority: 8},
		colLast:     {Title: "LAST DEPLOYMENT", Min: 16, Priority: 9},
		colRef:      {Title: "REF", Min: 15, Max: 40, Flex: 1, Priority: 6},
		colBy:       {Title: "BY", Min: 13, Priority: 2},
		colWhen:     {Title: "WHEN", Min: 6, Priority: 5},
		colApproval: {Title: "APPROVAL", Min: 8, Priority: 7},
	}
}

// LoadedMsg carries the environment list for one subscription key.
type LoadedMsg struct {
	Key   poller.Key
	Items []model.Environment
}

// depsMsg carries the deployments of one environment, fetched on selection.
type depsMsg struct {
	entry   *depEntry // the cache entry this fetch was started for
	Project string
	Env     string
	Items   []model.Deployment
	Err     error
}

// actionDoneMsg reports a successful write; the cached deployments are stale.
type actionDoneMsg struct{ Env string }

type depEntry struct {
	at       time.Time
	items    []model.Deployment
	err      error
	fetching bool
	lastID   int // the list's newest deployment ID when fetched
}

// Module is the palette entry for the environments view.
func Module() ui.Module {
	return ui.Module{
		Name: "environments", Alias: "env", Description: "Environments and deployments", NeedsProject: true,
		New: func(d ui.Deps) ui.View { return newView(d, time.Now) },
	}
}

// View is the environments screen.
type View struct {
	deps ui.Deps
	now  func() time.Time

	envs   []model.Environment
	loaded bool
	err    error
	jobs   []poller.Job

	cur    listview.Cursor
	state  string // all, available, stopped
	search listview.Search

	dockFocus bool
	dockSel   int
	cache     map[string]*depEntry

	pending    modal.Pending
	form       *form.Model
	formSubmit func(comment string) tea.Cmd

	frame int
	glint glint
}

func newView(d ui.Deps, now func() time.Time) *View {
	return &View{deps: d, now: now, state: stateAll, cache: map[string]*depEntry{}}
}

var (
	_ ui.View          = (*View)(nil)
	_ ui.InputCapturer = (*View)(nil)
	_ ui.Summarizer    = (*View)(nil)
)

func (v *View) key() poller.Key { return poller.Key("environments:" + v.deps.Project) }

// Init has nothing to do: the poller fetches immediately.
func (v *View) Init() tea.Cmd { return nil }

// Title is the crumb label.
func (v *View) Title() string { return "environments" }

// CapturingInput reports whether the search box, a form or a modal has focus.
func (v *View) CapturingInput() bool { return v.search.Active() || v.pending.Active() || v.form != nil }

// Subscriptions returns the single list poll. Deployments are never polled.
func (v *View) Subscriptions() []poller.Job {
	if v.jobs != nil {
		return v.jobs
	}
	key, project, client := v.key(), v.deps.Project, v.deps.Client
	v.jobs = []poller.Job{{
		Key:      key,
		Interval: listInterval,
		Fetch: func(ctx context.Context) (tea.Msg, bool, error) {
			items, err := client.ListEnvironments(ctx, project)
			if err != nil {
				return nil, false, err
			}
			return LoadedMsg{Key: key, Items: items}, false, nil
		},
	}}
	return v.jobs
}

// Summary implements ui.Summarizer for the shell's crumb line.
func (v *View) Summary(width int) string {
	if width <= 0 || !v.loaded {
		return ""
	}
	noun := "environments"
	if len(v.envs) == 1 {
		noun = "environment"
	}
	out := theme.Dim.Render(fmt.Sprintf("%d %s", len(v.envs), noun))
	waiting := 0
	for _, e := range v.envs {
		if e.Last != nil && e.Last.Status == statusBlocked {
			waiting++
		}
	}
	if waiting > 0 {
		out += "   " + theme.Warn.Render(fmt.Sprintf("⚑ %d waiting approval", waiting))
	}
	return ansi.Truncate(out, width, "")
}

// Hints lists the keys for the hints bar.
func (v *View) Hints() []ui.Hint {
	switch {
	case v.pending.Active():
		return []ui.Hint{{Key: "y/enter", Label: "confirm"}, {Key: "n/esc", Label: "cancel"}}
	case v.form != nil:
		return []ui.Hint{{Key: "ctrl+s", Label: "submit"}, {Key: "esc", Label: "cancel"}}
	case v.search.Active():
		return []ui.Hint{{Key: "enter", Label: "apply"}, {Key: "esc", Label: "clear"}}
	}
	ro := !v.deps.CanWrite
	return []ui.Hint{
		{Key: "j/k", Label: "move"},
		{Key: "tab", Label: "dock"},
		{Key: "enter", Label: "job log"},
		{Key: "a", Label: "approve", Disabled: ro},
		{Key: "x", Label: "reject", Disabled: ro},
		{Key: "R", Label: "rollback", Disabled: ro || !v.rollbackReady()},
		{Key: "s", Label: "stop", Disabled: ro},
		{Key: "S", Label: "state"},
		{Key: "/", Label: "search"},
	}
}

func (v *View) visible() []model.Environment {
	q := strings.ToLower(v.search.Query())
	var out []model.Environment
	for _, e := range v.envs {
		switch v.state {
		case stateAvailable:
			if e.State != stateAvailable {
				continue
			}
		case stateStopped:
			if e.State != stateStopped {
				continue
			}
		}
		if q != "" && !strings.Contains(strings.ToLower(e.Name), q) {
			continue
		}
		out = append(out, e)
	}
	return out
}

func (v *View) selected() (model.Environment, bool) {
	vis := v.visible()
	if v.cur.Sel < 0 || v.cur.Sel >= len(vis) {
		return model.Environment{}, false
	}
	return vis[v.cur.Sel], true
}

func (v *View) selectedName() string {
	e, _ := v.selected()
	return e.Name
}

// moveSel sets the cursor, resets the dock cursor when the environment
// changed and fetches its deployments when they are not cached.
func (v *View) moveSel(i int) tea.Cmd {
	before := v.selectedName()
	v.cur.Sel = i
	v.cur.Clamp(len(v.visible()))
	if v.selectedName() != before {
		v.dockSel = 0
	}
	return v.ensureDeps(false)
}

// ensureDeps returns the fetch command for the selected environment. A cache
// entry younger than deployTTL, or one still in flight, is never refetched.
// With onlyMissing the TTL is ignored, so a list refresh never refetches.
func (v *View) ensureDeps(onlyMissing bool) tea.Cmd {
	env, ok := v.selected()
	if !ok {
		return nil
	}
	if e := v.cache[env.Name]; e != nil && (e.fetching || (e.err == nil && (onlyMissing || v.now().Sub(e.at) < deployTTL))) {
		return nil
	}
	entry := &depEntry{fetching: true}
	if env.Last != nil {
		entry.lastID = env.Last.ID
	}
	v.cache[env.Name] = entry
	project, client, name := v.deps.Project, v.deps.Client, env.Name
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
		defer cancel()
		items, err := client.ListDeployments(ctx, project, name, deployLimit)
		return depsMsg{entry: entry, Project: project, Env: name, Items: items, Err: err}
	}
}

// Update handles poller results, deployments, action results and keys.
func (v *View) Update(msg tea.Msg) (ui.View, tea.Cmd) {
	switch m := msg.(type) {
	case LoadedMsg:
		if m.Key != v.key() {
			return v, nil
		}
		return v, v.onLoaded(m.Items)
	case ui.GlintMsg:
		v.glint = glint{name: m.Name, start: v.frame, end: v.frame + m.Frames}
	case depsMsg:
		if m.Project != v.deps.Project {
			return v, nil
		}
		if e := v.cache[m.Env]; e != nil && e == m.entry && e.fetching {
			*e = depEntry{at: v.now(), items: m.Items, err: m.Err, lastID: e.lastID}
		}
	case actionDoneMsg:
		delete(v.cache, m.Env)
		return v, nil
	case poller.ErrMsg:
		if m.Key == v.key() {
			v.err = m.Err
		}
	case ui.TickMsg:
		v.frame = m.Frame
	case tea.KeyMsg:
		return v, v.routeKey(m)
	}
	return v, nil
}

// onLoaded stores a list poll, drops the deployments that went stale and keeps
// the cursor on the same environment.
func (v *View) onLoaded(items []model.Environment) tea.Cmd {
	name := v.selectedName()
	celebrate := v.deps.ProductionCelebration(v.envs, items)
	v.envs, v.loaded, v.err = items, true, nil
	// A changed newest deployment makes the cached history stale: one refetch per real change.
	for _, e := range v.envs {
		if c := v.cache[e.Name]; c != nil && !c.fetching && e.Last != nil && c.lastID != e.Last.ID {
			delete(v.cache, e.Name)
		}
	}
	for i, e := range v.visible() {
		if e.Name == name {
			v.cur.Sel = i
			break
		}
	}
	v.cur.Clamp(len(v.visible()))
	if v.selectedName() != name {
		v.dockSel = 0
	}
	return tea.Batch(v.ensureDeps(true), celebrate)
}

func (v *View) routeKey(m tea.KeyMsg) tea.Cmd {
	switch {
	case v.form != nil:
		return v.formKey(m)
	case v.pending.Active():
		return v.pending.Key(m)
	case v.search.Active():
		return v.searchKey(m)
	}
	return v.listKey(m)
}

func (v *View) listKey(m tea.KeyMsg) tea.Cmd {
	env, hasEnv := v.selected()
	switch m.String() {
	case "j", "down":
		return v.move(1)
	case "k", "up":
		return v.move(-1)
	case "g", "home":
		return v.jump(true)
	case "G", "end":
		return v.jump(false)
	case "tab":
		if hasEnv {
			v.dockFocus = !v.dockFocus
		}
	case "S":
		v.state = map[string]string{stateAll: stateAvailable, stateAvailable: stateStopped, stateStopped: stateAll}[v.state]
		v.cur.Sel, v.dockSel = 0, 0
		return v.ensureDeps(false)
	case "/":
		v.search.Start()
	case "esc":
		if v.dockFocus {
			v.dockFocus = false
			return nil
		}
		v.search.Set("")
		v.cur.Sel, v.dockSel = 0, 0
		return v.ensureDeps(false)
	case "enter":
		if hasEnv {
			return v.openJobLog(env)
		}
	case "a":
		return v.startDecision(env, hasEnv, true)
	case "x":
		return v.startDecision(env, hasEnv, false)
	case "R":
		return v.startRollback(env, hasEnv)
	case "s":
		return v.startStop(env, hasEnv)
	}
	return nil
}

// move steps the dock cursor when the dock has focus, else the list cursor.
func (v *View) move(d int) tea.Cmd {
	if v.dockFocus {
		if env, ok := v.selected(); ok {
			items := v.dockItems(env)
			v.dockSel = max(min(v.dockCursor(items)+d, len(items)-1), 0)
		}
		return nil
	}
	return v.moveSel(v.cur.Sel + d)
}

func (v *View) jump(top bool) tea.Cmd {
	if v.dockFocus {
		if env, ok := v.selected(); ok {
			items := v.dockItems(env)
			v.dockSel = 0
			if !top {
				v.dockSel = max(len(items)-1, 0)
			}
		}
		return nil
	}
	if top {
		return v.moveSel(0)
	}
	return v.moveSel(len(v.visible()) - 1)
}

func (v *View) searchKey(m tea.KeyMsg) tea.Cmd {
	switch v.search.Key(m) {
	case listview.Cleared:
		v.cur.Sel, v.dockSel = 0, 0
		return v.ensureDeps(false)
	case listview.Applied:
		return v.ensureDeps(false)
	case listview.Edited:
		// Typing only narrows the list; deployments are fetched when the search is applied.
		v.cur.Sel, v.dockSel = 0, 0
	case listview.Down:
		return v.moveSel(v.cur.Sel + 1)
	case listview.Up:
		return v.moveSel(v.cur.Sel - 1)
	}
	return nil
}

func (v *View) formKey(m tea.KeyMsg) tea.Cmd {
	submitted, canceled := v.form.Update(m)
	switch {
	case canceled:
		v.form, v.formSubmit = nil, nil
	case submitted:
		vals, _, err := v.form.Values()
		if err != nil {
			return nil
		}
		comment, _ := vals["comment"].(string)
		fn := v.formSubmit
		v.form, v.formSubmit = nil, nil
		if fn != nil {
			return fn(comment)
		}
	}
	return nil
}

// write runs a REST write off the update loop and reports the outcome; the
// deployments cached for env are stale afterwards.
func (v *View) write(env, done string, call func(ctx context.Context, c gitlab.Client, project string) error) tea.Cmd {
	client, project := v.deps.Client, v.deps.Project
	return ui.WriteAction(telemetry.ActionEnvironment, done, func(ctx context.Context) error { return call(ctx, client, project) }, actionDoneMsg{Env: env})
}

// writable returns the selected environment, or the command that explains why not.
func (v *View) writable(ok bool) (tea.Cmd, bool) {
	if !v.deps.CanWrite {
		return ui.ReadOnlyToast(), false
	}
	return nil, ok
}

func (v *View) startDecision(env model.Environment, ok, approve bool) tea.Cmd {
	if cmd, ok := v.writable(ok); !ok {
		return cmd
	}
	items := v.dockItems(env)
	target, found := approvalTarget(items, v.dockCursor(items))
	if !found {
		return ui.Toast("no deployment waiting for approval")
	}
	title, label, required := fmt.Sprintf("approve #%d on %s", target.IID, env.Name), "Approve", false
	if !approve {
		title, label, required = fmt.Sprintf("reject #%d on %s", target.IID, env.Name), "Reject", true
	}
	f := form.New(title, []form.Field{{Key: "comment", Label: "Comment", Kind: form.KindText, Required: required}}, false)
	f.SubmitLabel = label
	v.form = f
	v.formSubmit = func(comment string) tea.Cmd {
		done := fmt.Sprintf("approved #%d on %s", target.IID, env.Name)
		if !approve {
			done = fmt.Sprintf("rejected #%d on %s", target.IID, env.Name)
		}
		return v.write(env.Name, done, func(ctx context.Context, c gitlab.Client, project string) error {
			return c.ApproveDeployment(ctx, project, target.ID, approve, comment)
		})
	}
	return nil
}

func (v *View) startStop(env model.Environment, ok bool) tea.Cmd {
	if cmd, ok := v.writable(ok); !ok {
		return cmd
	}
	if env.State == stateStopped {
		return ui.Toast(env.Name + " is already stopped")
	}
	c := modal.NewConfirm("stop "+env.Name, fmt.Sprintf("Stop environment %s? Its stop job runs and the environment becomes stopped.", env.Name))
	v.pending.Ask(c, func() tea.Cmd {
		return v.write(env.Name, "stopping "+env.Name, func(ctx context.Context, c gitlab.Client, project string) error {
			return c.StopEnvironment(ctx, project, env.ID)
		})
	})
	return nil
}

// openJobLog pushes the log of the deployment's deploy job.
func (v *View) openJobLog(env model.Environment) tea.Cmd {
	items := v.dockItems(env)
	if len(items) == 0 {
		return ui.Toast("no deployments yet")
	}
	d := items[v.dockCursor(items)]
	if d.DeployableJobID <= 0 {
		return ui.Toast(fmt.Sprintf("deployment #%d has no job", d.IID))
	}
	lv := joblog.New(v.deps, v.deps.Project, d.DeployableJobID, fmt.Sprintf("%s #%d", env.Name, d.IID))
	return func() tea.Msg { return ui.PushMsg{View: lv} }
}

// age is a short relative time ("4m", "2h", "3d").
func (v *View) age(t time.Time) string { return textfmt.Ago(v.now(), t, "-", false) }

// padTo pads s with plain spaces to n cells (never truncates).
func padTo(s string, n int) string {
	return s + strings.Repeat(" ", max(n-ansi.StringWidth(s), 0))
}

func (v *View) filterLine(width int) string {
	if v.search.Active() {
		return v.search.Line(width)
	}
	name := "all"
	if q := v.search.Query(); q != "" {
		name = q
	}
	left := strings.Join([]string{
		chip.Render("tier", "all", false),
		chip.Render("state", v.state, v.state != stateAll),
		chip.Render("name", name, name != "all"),
	}, "  ")
	right := chip.Legend([2]string{"/", "search"})
	return textfmt.JoinLR(left, right, width)
}

func (v *View) stateCell(e model.Environment, style func(lipgloss.Style) lipgloss.Style) string {
	switch {
	case e.State == stateStopped:
		return style(theme.Dim).Render("⊘ stopped")
	case e.State == "stopping":
		return style(theme.Warn).Render("◐ stopping")
	case e.Last != nil && (e.Last.Status == "running" || e.Last.Status == "created"):
		return style(theme.StatusStyle(model.StatusRunning)).Render(theme.StatusIcon(model.StatusRunning, v.frame) + " deploying")
	}
	return style(theme.OK).Render("✓ " + e.State)
}

func (v *View) row(e model.Environment, selected bool, l table.Layout) string {
	stopped := e.State == stateStopped
	// style applies the selection background and, for stopped rows, the Dim colour.
	style := func(s lipgloss.Style) lipgloss.Style {
		if stopped {
			s = theme.Dim
		}
		if selected {
			s = s.Background(theme.ColorSelected)
		}
		return s
	}
	plain := style(lipgloss.NewStyle())
	last, ref, by, when, appr := style(theme.Dim).Render("—"), "", "", "", style(theme.Dim).Render("—")
	if d := e.Last; d != nil {
		last = style(deployStatusStyle(d)).Render(deployStatusText(d, v.frame))
		ref = v.refCell(*d, l.Widths[colRef], style)
		by = plain.Render(d.User)
		when = style(theme.Dim).Render(v.age(d.CreatedAt))
		if e.ApprovalsNeeded > 0 && d.Status == statusBlocked {
			appr = style(theme.Warn.Bold(true)).Render(fmt.Sprintf("⚑ %d", e.ApprovalsNeeded))
		}
	}
	_, marker := listview.RowStyle(selected)
	cells := []string{
		colName:     v.nameCell(e.Name, style, !stopped),
		colTier:     style(theme.Dim).Render(e.Tier),
		colState:    v.stateCell(e, style),
		colLast:     last,
		colRef:      ref,
		colBy:       by,
		colWhen:     when,
		colApproval: appr,
	}
	return style(theme.Accent).Render(marker) + l.RowStyled(cells, colGap, plain)
}

func deployStatusText(d *model.Deployment, frame int) string {
	if d.Status == statusBlocked {
		return fmt.Sprintf("⚑ #%d blocked", d.IID)
	}
	st := model.Status(d.Status)
	return fmt.Sprintf("%s #%d %s", theme.StatusIcon(st, frame), d.IID, d.Status)
}

func deployStatusStyle(d *model.Deployment) lipgloss.Style {
	if d.Status == statusBlocked {
		return theme.Warn
	}
	return theme.StatusStyle(model.Status(d.Status))
}

// refCell is "ref sha"; a long ref is cut so the SHA always stays visible.
func (v *View) refCell(d model.Deployment, w int, style func(lipgloss.Style) lipgloss.Style) string {
	sha := d.SHA
	room := w - ansi.StringWidth(sha) - 1
	if sha == "" || room < 4 {
		return style(theme.Accent2).Render(d.Ref)
	}
	ref := ansi.Truncate(d.Ref, room, "…")
	return style(theme.Accent2).Render(ref) +
		style(lipgloss.NewStyle()).Render(" ") + style(theme.Dim).Render(sha)
}

// View renders the list, the dock and any open form or modal.
func (v *View) View(width, height int) string {
	if width <= 0 || height <= 0 {
		return ""
	}
	cols := columns()
	layout := table.Compute(cols, max(width-listview.MarkerWidth, 0), colGap)
	dock := v.dock(width, height)
	rows := max(height-chromeLines-len(dock), 0)

	vis := v.visible()
	body := listview.Body(listview.Spec{
		Loaded: v.loaded, Err: v.err, ErrText: ui.ErrText, What: "environments",
		Empty:   "no environments yet for " + v.deps.Project,
		NoMatch: "no environments match the filters",
		Total:   len(v.envs), Rows: rows, Sel: v.cur.Sel, N: len(vis),
		Row: func(i int, sel bool) string { return v.row(vis[i], sel, layout) },
	}, width)
	if len(body) > rows {
		body = body[:rows]
	}

	lines := append([]string{v.filterLine(width), ansi.Truncate(listview.Header(layout, cols, width), width, "")}, body...)
	if len(dock) > 0 {
		lines = append(lines, "")
		lines = append(lines, dock...)
	}
	if len(lines) > height {
		lines = lines[:height]
	}
	out := strings.Join(lines, "\n")
	switch {
	case v.form != nil:
		return ui.Overlay(out, v.form.View(width, height), width, height)
	case v.pending.Active():
		return ui.Overlay(out, v.pending.View(width), width, height)
	}
	return out
}

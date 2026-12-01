// Package runners is the :runners module: project and group runners, their
// current jobs and pause/resume.
package runners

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
	"gitlab.com/yagizkambak/glabby/internal/ui/components/listview"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/modal"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/table"
	"gitlab.com/yagizkambak/glabby/internal/ui/textfmt"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

const (
	pollInterval  = 30 * time.Second
	jobsCacheTTL  = 30 * time.Second
	fetchTimeout  = 30 * time.Second
	actionTimeout = 30 * time.Second
	detailJobs    = 20                     // jobs fetched for the detail box
	listJobs      = 50                     // jobs fetched for the pushed list
	lastIcons     = 8                      // status icons in "last jobs"
	debounce      = 300 * time.Millisecond // selection settles before jobs are fetched
	minDetailW    = 5                      // narrower than this the detail box is skipped
	// chrome: filter line, header, instance line, blank line and the 5-line detail box.
	chromeLines = 9
	colGap      = 1
)

// Column indexes into columns().
const (
	colStatus = iota
	colID
	colDesc
	colType
	colTags
	colVersion
	colJobs
	colContacted
)

// columns are listed by priority, the least important are hidden first:
// JOBS, TYPE, VERSION, TAGS, CONTACTED, ID, DESCRIPTION, STATUS.
func columns() []table.Column {
	return []table.Column{
		colStatus:    {Title: "STATUS", Min: 10, Priority: 10},
		colID:        {Title: "ID", Min: 8, Priority: 8},
		colDesc:      {Title: "DESCRIPTION", Min: 16, Flex: 3, Priority: 9},
		colType:      {Title: "TYPE", Min: 8, Priority: 4},
		colTags:      {Title: "TAGS", Min: 14, Flex: 2, Priority: 6},
		colVersion:   {Title: "VERSION", Min: 9, Priority: 5},
		colJobs:      {Title: "JOBS", Min: 8, Priority: 3},
		colContacted: {Title: "CONTACTED", Min: 9, Priority: 7},
	}
}

// loadedMsg carries one poll of the project and group runners.
type loadedMsg struct {
	Key   poller.Key
	Items []model.Runner
}

// jobsMsg carries the recent jobs of one runner.
type jobsMsg struct {
	Project  string
	RunnerID int
	Jobs     []model.ProjectJob
	Err      error
}

// debounceMsg fires after the selection rested on runner ID for debounce.
type debounceMsg struct{ ID int }

// countMsg carries the instance runner count requested with `i`.
type countMsg struct {
	Project string
	N       int
	Err     error
}

// jobsEntry is the per-runner job cache; at is when the answer arrived.
type jobsEntry struct {
	jobs    []model.ProjectJob
	err     error
	at      time.Time
	loading bool
}

// Module is the palette entry for the runners view.
func Module() ui.Module {
	return ui.Module{
		Name: "runners", Alias: "rn", Description: "Project and group runners", NeedsProject: true,
		New: func(d ui.Deps) ui.View { return newView(d, time.Now) },
	}
}

// View is the runner list screen.
type View struct {
	deps    ui.Deps
	now     func() time.Time
	after   func(time.Duration, func(time.Time) tea.Msg) tea.Cmd
	items   []model.Runner
	loaded  bool
	err     error
	jobs    []poller.Job
	jobKey  poller.Key
	cache   map[int]*jobsEntry
	cur     listview.Cursor
	frame   int
	search  listview.Search
	width   int
	height  int
	pending modal.Pending

	instanceShown bool
	instanceN     int
	instanceKnown bool
	instanceBusy  bool
	instanceAt    time.Time
	instanceErr   error
}

func newView(d ui.Deps, now func() time.Time) *View {
	return &View{deps: d, now: now, after: tea.Tick, cache: map[int]*jobsEntry{}}
}

var (
	_ ui.View          = (*View)(nil)
	_ ui.InputCapturer = (*View)(nil)
	_ ui.Summarizer    = (*View)(nil)
)

func (v *View) key() poller.Key { return poller.Key("runners:" + v.deps.Project) }

// Init has nothing to do: the poller fetches immediately.
func (v *View) Init() tea.Cmd { return nil }

// Title is the crumb label.
func (v *View) Title() string { return "runners" }

// CapturingInput reports whether the search box or confirm modal has focus.
func (v *View) CapturingInput() bool { return v.search.Active() || v.pending.Active() }

// Hints lists the keys for the hints bar.
func (v *View) Hints() []ui.Hint {
	if v.pending.Active() {
		return []ui.Hint{{Key: "y/enter", Label: "confirm"}, {Key: "n/esc", Label: "cancel"}}
	}
	if v.search.Active() {
		return []ui.Hint{{Key: "enter", Label: "apply"}, {Key: "esc", Label: "clear"}}
	}
	return []ui.Hint{
		{Key: "j/k", Label: "move"},
		{Key: "/", Label: "search"},
		{Key: "enter", Label: "jobs"},
		{Key: "p", Label: "pause/resume", Disabled: !v.deps.CanWrite},
		{Key: "i", Label: "instance"},
	}
}

// Subscriptions returns the single polling job.
func (v *View) Subscriptions() []poller.Job {
	key := v.key()
	if v.jobs != nil && v.jobKey == key {
		return v.jobs
	}
	v.jobKey = key
	v.jobs = []poller.Job{{
		Key:      key,
		Interval: pollInterval,
		Fetch: func(ctx context.Context) (tea.Msg, bool, error) {
			items, err := v.deps.Client.ListRunners(ctx, v.deps.Project)
			if err != nil {
				return nil, false, err
			}
			return loadedMsg{Key: key, Items: items}, false, nil
		},
	}}
	return v.jobs
}

func (v *View) visible() []model.Runner {
	query := v.search.Query()
	if query == "" {
		return v.items
	}
	q := strings.ToLower(query)
	var out []model.Runner
	for _, r := range v.items {
		hay := strings.ToLower(fmt.Sprintf("%d %s %s %s", r.ID, r.Description, r.Type, strings.Join(r.Tags, " ")))
		if strings.Contains(hay, q) {
			out = append(out, r)
		}
	}
	return out
}

func (v *View) clamp() {
	v.cur.Clamp(len(v.visible()))
}

func (v *View) selected() (model.Runner, bool) {
	vis := v.visible()
	if v.cur.Sel < 0 || v.cur.Sel >= len(vis) {
		return model.Runner{}, false
	}
	return vis[v.cur.Sel], true
}

// Update handles poller results, fetched details, ticks and keys.
func (v *View) Update(msg tea.Msg) (ui.View, tea.Cmd) {
	switch m := msg.(type) {
	case loadedMsg:
		return v, v.onLoaded(m)
	case debounceMsg:
		if r, ok := v.selected(); ok && r.ID == m.ID && v.needsJobs(r.ID) {
			return v, v.fetchJobs(r.ID)
		}
	case jobsMsg:
		if m.Project == v.deps.Project {
			v.cache[m.RunnerID] = &jobsEntry{jobs: m.Jobs, err: m.Err, at: v.now()}
		}
	case countMsg:
		if m.Project == v.deps.Project {
			v.instanceBusy = false
			v.instanceN, v.instanceKnown, v.instanceErr = m.N, m.Err == nil, m.Err
		}
	case poller.ErrMsg:
		if m.Key == v.key() {
			v.err = m.Err
		}
	case ui.ResizeMsg:
		v.width, v.height = m.Width, m.Height
	case ui.TickMsg:
		v.frame = m.Frame
	case tea.KeyMsg:
		return v, v.onKey(m)
	}
	return v, nil
}

func (v *View) onKey(m tea.KeyMsg) tea.Cmd {
	switch {
	case v.pending.Active():
		return v.pending.Key(m)
	case v.search.Active():
		return v.searchKey(m)
	}
	return v.listKey(m)
}

// onLoaded stores a poll result and keeps the selection on the same runner.
func (v *View) onLoaded(m loadedMsg) tea.Cmd {
	if m.Key != v.key() {
		return nil
	}
	selID := -1
	if r, ok := v.selected(); ok {
		selID = r.ID
	}
	v.items, v.loaded, v.err = m.Items, true, nil
	for i, r := range v.visible() {
		if r.ID == selID {
			v.cur.Sel = i
			break
		}
	}
	v.clamp()
	// Only the first sight of a runner fetches here; refreshing expired
	// entries on every poll would be polling outside the poller.
	if r, ok := v.selected(); ok && v.cache[r.ID] == nil {
		return v.fetchJobs(r.ID)
	}
	return nil
}

// needsJobs reports whether runner id has no fresh or in-flight jobs answer.
// An in-flight entry only counts for fetchTimeout: its answer may have been
// delivered to another view (after enter) and never reach this one.
func (v *View) needsJobs(id int) bool {
	e, ok := v.cache[id]
	if !ok {
		return true
	}
	age := v.now().Sub(e.at)
	if e.loading {
		return age >= fetchTimeout
	}
	return age >= jobsCacheTTL
}

// scheduleJobs debounces selection changes: it returns a one-shot timer that
// fetches only if the same runner is still selected when it fires. Errors are
// cached too, so a failing endpoint is retried at most once per jobsCacheTTL.
func (v *View) scheduleJobs() tea.Cmd {
	r, ok := v.selected()
	if !ok || !v.needsJobs(r.ID) {
		return nil
	}
	id := r.ID
	return v.after(debounce, func(time.Time) tea.Msg { return debounceMsg{ID: id} })
}

func (v *View) fetchJobs(id int) tea.Cmd {
	v.cache[id] = &jobsEntry{loading: true, at: v.now()}
	project, client := v.deps.Project, v.deps.Client
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), fetchTimeout)
		defer cancel()
		jobs, err := client.RunnerJobs(ctx, id, detailJobs)
		return jobsMsg{Project: project, RunnerID: id, Jobs: jobs, Err: err}
	}
}

// startPause asks to pause or resume the selected runner.
func (v *View) startPause() tea.Cmd {
	if !v.deps.CanWrite {
		return ui.ReadOnlyToast()
	}
	r, ok := v.selected()
	if !ok {
		return nil
	}
	verb, done := "Pause", "paused"
	if r.Paused {
		verb, done = "Resume", "resumed"
	}
	client, id, pause := v.deps.Client, r.ID, !r.Paused
	v.pending.Ask(modal.NewConfirm(verb+" runner", fmt.Sprintf("%s runner #%d (%s)?", verb, r.ID, r.Description)), func() tea.Cmd {
		return ui.WriteAction(telemetry.ActionRunnerAction, fmt.Sprintf("%s runner #%d", done, id), func(ctx context.Context) error {
			return client.SetRunnerPaused(ctx, id, pause)
		})
	})
	return nil
}

// toggleInstance shows or hides the instance runner count; the count is
// fetched once, the first time it is shown.
func (v *View) toggleInstance() tea.Cmd {
	v.instanceShown = !v.instanceShown
	if !v.instanceShown || v.instanceKnown || (v.instanceBusy && v.now().Sub(v.instanceAt) < fetchTimeout) {
		return nil
	}
	counter, ok := v.deps.Client.(gitlab.InstanceRunnerCounter)
	if !ok {
		v.instanceShown = false
		return ui.Toast("instance runner count is not available")
	}
	v.instanceBusy, v.instanceErr, v.instanceAt = true, nil, v.now()
	project := v.deps.Project
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), fetchTimeout)
		defer cancel()
		n, err := counter.CountInstanceRunners(ctx, project)
		return countMsg{Project: project, N: n, Err: err}
	}
}

func (v *View) openJobs() tea.Cmd {
	r, ok := v.selected()
	if !ok {
		return nil
	}
	nv := newJobsView(v.deps, r, v.now)
	return func() tea.Msg { return ui.PushMsg{View: nv} }
}

func (v *View) listKey(m tea.KeyMsg) tea.Cmd {
	if v.cur.Move(m.String(), len(v.visible()), 0) {
		return v.scheduleJobs()
	}
	switch m.String() {
	case "/":
		v.search.Start()
		return nil
	case "enter":
		return v.openJobs()
	case "p":
		return v.startPause()
	case "i":
		return v.toggleInstance()
	case "esc":
		v.search.Set("")
		v.clamp()
	}
	return v.scheduleJobs()
}

func (v *View) searchKey(m tea.KeyMsg) tea.Cmd {
	switch v.search.Key(m) {
	case listview.Cleared, listview.Edited:
		v.cur.Sel = 0
	case listview.Down:
		v.cur.Move("j", len(v.visible()), 0)
	case listview.Up:
		v.cur.Move("k", len(v.visible()), 0)
	}
	return v.scheduleJobs()
}

func (v *View) filterLine(width int) string {
	if v.search.Active() {
		return v.search.Line(width)
	}
	scope := chip.Render("scope", "project+group", true)
	if q := v.search.Query(); q != "" {
		scope += "  " + chip.Render("search", q, true)
	}
	left := scope + "  " + chip.Render("status", "all", false)
	right := chip.Legend([2]string{"/", "search"})
	return textfmt.JoinLR(left, right, width)
}

func (v *View) instanceLine(width int) string {
	host := v.deps.Context.Host
	if host == "" {
		host = "instance"
	}
	text := "instance runners: hidden · i counts them"
	switch {
	case v.instanceErr != nil:
		text = "instance runners: could not count: " + ui.ErrText(v.instanceErr)
	case v.instanceShown && v.instanceBusy:
		text = fmt.Sprintf("instance runners (%s shared): counting…", host)
	case v.instanceShown && v.instanceKnown:
		text = fmt.Sprintf("instance runners (%s shared): %d online · i hides count", host, v.instanceN)
	}
	return theme.Dim.Render(ansi.Truncate(text, width, "…"))
}

// View renders the list, the instance line and the detail box.
func (v *View) View(width, height int) string {
	vis := v.visible()
	showBox := height >= chromeLines+1 && width >= minDetailW
	rows := max(height-3, 0)
	if showBox {
		rows = height - chromeLines
	}
	cols := columns()
	layout := table.Compute(cols, max(width-listview.MarkerWidth, 0), colGap)
	lines := []string{v.filterLine(width), listview.Header(layout, cols, width)}

	newest := newestVersion(v.items)
	body := listview.Body(listview.Spec{
		Loaded: v.loaded, Err: v.err, ErrText: ui.ErrText, What: "runners",
		Empty:   "no project or group runners for " + v.deps.Project,
		NoMatch: "no runners match " + v.search.Query(),
		Total:   len(v.items), Rows: rows, Sel: v.cur.Sel, N: len(vis),
		Row: func(i int, sel bool) string { return v.row(vis[i], sel, layout, newest) },
	}, width)
	lines = append(lines, body...)
	lines = append(lines, v.instanceLine(width))
	if showBox {
		lines = append(lines, "")
		lines = append(lines, v.detail(width)...)
	}
	if len(lines) > height {
		lines = lines[:max(height, 0)]
	}
	out := strings.Join(lines, "\n")
	if v.pending.Active() {
		return ui.Overlay(out, v.pending.View(width), width, height)
	}
	return out
}

// runningLine describes the job a busy runner executes, from its cached jobs.
func (v *View) runningLine(r model.Runner) string {
	e, ok := v.cache[r.ID]
	switch {
	case !ok || e.loading:
		return theme.Dim.Render("loading jobs…")
	case e.err != nil:
		return theme.Warn.Render("⚠ jobs: " + ui.ErrText(e.err))
	}
	for _, j := range e.jobs {
		if j.Status != model.StatusRunning {
			continue
		}
		s := fmt.Sprintf("running %s", j.Name)
		if j.PipelineIID > 0 {
			s += fmt.Sprintf(" #%d", j.PipelineIID)
		}
		if mr := textfmt.MRRef(j.Ref); mr != j.Ref {
			s += " " + mr
		}
		if !j.StartedAt.IsZero() {
			s += " " + textfmt.Short(v.now().Sub(j.StartedAt))
		}
		return theme.StatusStyle(model.StatusRunning).Render(s)
	}
	return theme.Dim.Render("— idle")
}

func (v *View) detail(width int) []string {
	inner := max(width-4, 1)
	var title, hint string
	var l1, l2, l3 string
	if r, ok := v.selected(); ok {
		title = fmt.Sprintf("#%d %s", r.ID, r.Description)
		verb := "pause"
		if r.Paused {
			verb = "resume"
		}
		if v.deps.CanWrite {
			hint = theme.Key.Render("p") + " " + verb
		} else {
			hint = theme.Dim.Render("p " + verb)
		}
		l1 = v.runningLine(r)
		executor := r.Executor
		if executor == "" {
			executor = "-"
		}
		platform := r.Platform
		if platform == "" {
			platform = "-"
		}
		l2 = theme.Dim.Render(fmt.Sprintf("executor %s · %s", executor, platform))
		last := theme.Dim.Render("-")
		if e, ok := v.cache[r.ID]; ok && !e.loading && e.err == nil && len(e.jobs) > 0 {
			last = jobIcons(e.jobs, lastIcons, v.frame, func(s lipgloss.Style) lipgloss.Style { return s })
		}
		l3 = theme.Dim.Render("last jobs ") + last + "   " + theme.Dim.Render("enter lists jobs on this runner")
	}
	box := func(s string) string {
		return theme.Border.Render("│ ") + textfmt.Fit(s, inner) + theme.Border.Render(" │")
	}
	return []string{
		v.detailTop(title, hint, width),
		box(l1), box(l2), box(l3),
		theme.Border.Render("└" + strings.Repeat("─", max(width-2, 0)) + "┘"),
	}
}

// detailTop draws the box's top border with the title on the left and the
// p-key hint on the right; the hint goes first when the width is short.
func (v *View) detailTop(title, hint string, width int) string {
	b := theme.Border
	hintW := ansi.StringWidth(hint)
	// "┌─ " title " " fill " " hint " ─┐"
	avail := width - hintW - 8
	if hint == "" || avail < 2 {
		t := ansi.Truncate(title, max(width-6, 0), "…")
		return b.Render(ansi.Truncate("┌─ "+t+" "+strings.Repeat("─", max(width-ansi.StringWidth(t)-5, 0))+"┐", width, ""))
	}
	t := ansi.Truncate(title, avail-1, "…")
	fill := avail - ansi.StringWidth(t)
	return b.Render("┌─ "+t+" "+strings.Repeat("─", fill)+" ") + hint + b.Render(" ─┐")
}

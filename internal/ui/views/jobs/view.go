// Package jobs is the :jobs module: the latest jobs of the project, grouped by status tab.
package jobs

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/poller"
	"gitlab.com/yagizkambak/glabby/internal/telemetry"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/chip"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/form"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/listview"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/modal"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/table"
	"gitlab.com/yagizkambak/glabby/internal/ui/filedialog"
	"gitlab.com/yagizkambak/glabby/internal/ui/textfmt"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
	"gitlab.com/yagizkambak/glabby/internal/ui/views/joblog"
	"gitlab.com/yagizkambak/glabby/internal/ui/views/pipeline"
)

const (
	// jobsLimit is how many of the latest jobs one poll loads; tab counts come from them.
	jobsLimit = 100
	// minInterval is the base poll interval of this module.
	minInterval = 10 * time.Second
	// historyLen is the number of earlier runs shown in the detail box.
	historyLen = 5
	// chromeLines: tab line, header, blank separator and the 5-line detail box.
	chromeLines = 8
	colGap      = 1
	detailLines = 3
	minDetailW  = 5 // narrower than this the detail box is skipped
)

// tab is one status tab; tabAll shows every loaded job.
type tab int

const (
	tabFailed tab = iota
	tabRunning
	tabPending
	tabManual
	tabAll
	tabCount
)

func tabNames() [tabCount]string {
	return [tabCount]string{"failed", "running", "pending", "manual", "all"}
}

// tabStatus is the status whose colour the tab count uses.
func tabStatus() [tabCount]model.Status {
	return [tabCount]model.Status{
		model.StatusFailed, model.StatusRunning, model.StatusPending, model.StatusManual, model.StatusSuccess,
	}
}

func inTab(t tab, s model.Status) bool {
	switch t {
	case tabFailed:
		return s == model.StatusFailed
	case tabRunning:
		return s == model.StatusRunning
	case tabPending:
		return isPending(s)
	case tabManual:
		return s == model.StatusManual
	}
	return true
}

func isPending(s model.Status) bool {
	switch s {
	case model.StatusPending, model.StatusWaitingForResource, model.StatusPreparing, model.StatusScheduled, model.StatusCreated:
		return true
	}
	return false
}

// Column indexes into columns().
const (
	colStatus = iota
	colJob
	colStage
	colPipeline
	colRef
	colReason
	colRunner
	colDur
	colQueued
	colAge
)

// columns are sized for 118 columns; on narrow widths the lowest Priority goes first
// (runner, queued, stage, age, duration, ...).
func columns() []table.Column {
	return []table.Column{
		colStatus:   {Title: "STATUS", Min: 11, Priority: 10},
		colJob:      {Title: "JOB", Min: 16, Flex: 3, Priority: 9},
		colStage:    {Title: "STAGE", Min: 8, Max: 16, Flex: 1, Priority: 3},
		colPipeline: {Title: "PIPELINE", Min: 8, Priority: 6},
		colRef:      {Title: "REF", Min: 6, Max: 20, Flex: 1, Priority: 7},
		colReason:   {Title: "REASON", Min: 20, Max: 60, Flex: 2, Priority: 8},
		colRunner:   {Title: "RUNNER", Min: 17, Max: 36, Flex: 1, Priority: 1},
		colDur:      {Title: "DUR", Min: 7, Priority: 5},
		colQueued:   {Title: "QUEUED", Min: 8, Priority: 2},
		colAge:      {Title: "AGE", Min: 4, Priority: 4},
	}
}

// LoadedMsg carries the latest jobs for one subscription key.
type LoadedMsg struct {
	Key   poller.Key
	Items []model.ProjectJob
}

// Module is the palette entry for the jobs view.
func Module() ui.Module {
	return ui.Module{
		Name: "jobs", Alias: "j", Description: "Project jobs by status", NeedsProject: true,
		New: func(d ui.Deps) ui.View { return newView(d, time.Now) },
	}
}

// View is the project jobs screen.
type View struct {
	deps     ui.Deps
	now      func() time.Time
	items    []model.ProjectJob
	tab      tab
	loaded   bool
	cur      listview.Cursor
	frame    int
	search   listview.Search
	err      error
	jobs     []poller.Job
	jobKey   poller.Key
	pending  modal.Pending
	playForm *form.Model
	playJob  model.ProjectJob
	dl       filedialog.Dialog
}

func newView(d ui.Deps, now func() time.Time) *View {
	return &View{deps: d, now: now, tab: tabFailed}
}

var (
	_ ui.View          = (*View)(nil)
	_ ui.InputCapturer = (*View)(nil)
	_ ui.Summarizer    = (*View)(nil)
)

func (v *View) key() poller.Key {
	return poller.Key(fmt.Sprintf("jobs:%s:%d", v.deps.Project, jobsLimit))
}

// Init has nothing to do: the poller fetches immediately.
func (v *View) Init() tea.Cmd { return nil }

// Title is the crumb label.
func (v *View) Title() string { return "jobs" }

// CapturingInput reports whether the search box, a modal or the play form has focus.
func (v *View) CapturingInput() bool {
	return v.search.Active() || v.pending.Active() || v.playForm != nil || v.dl.Active()
}

// Hints lists the keys for the hints bar.
func (v *View) Hints() []ui.Hint {
	switch {
	case v.dl.Shown():
		return v.dl.Hints()
	case v.pending.Active():
		return []ui.Hint{{Key: "y/enter", Label: "confirm"}, {Key: "n/esc", Label: "cancel"}}
	case v.playForm != nil:
		return []ui.Hint{{Key: "ctrl+a", Label: "+var"}, {Key: "ctrl+s", Label: "play"}, {Key: "esc", Label: "cancel"}}
	case v.search.Active():
		return []ui.Hint{{Key: "enter", Label: "apply"}, {Key: "esc", Label: "clear"}}
	}
	ro := !v.deps.CanWrite
	return []ui.Hint{
		{Key: "j/k", Label: "move"},
		{Key: "1-5", Label: "status"},
		{Key: "/", Label: "search", Prio: 1},
		{Key: "enter", Label: "log", Prio: 2},
		{Key: "g", Label: "graph"},
		filedialog.Hint(v.deps),
		{Key: "r", Label: "retry", Disabled: ro, Prio: 1},
		{Key: "c", Label: "cancel", Disabled: ro, Prio: 1},
		{Key: "p", Label: "play", Disabled: ro},
	}
}

// Subscriptions returns the single polling job; all tabs share its data.
func (v *View) Subscriptions() []poller.Job {
	key := v.key()
	if v.jobs != nil && v.jobKey == key {
		return v.jobs
	}
	v.jobKey = key
	project, client := v.deps.Project, v.deps.Client
	v.jobs = []poller.Job{{
		Key:      key,
		Interval: ui.PollInterval(v.deps.Context, minInterval),
		Fetch: func(ctx context.Context) (tea.Msg, bool, error) {
			items, err := client.ListProjectJobs(ctx, project, nil, jobsLimit)
			if err != nil {
				return nil, false, err
			}
			return LoadedMsg{Key: key, Items: items}, false, nil
		},
	}}
	return v.jobs
}

func (v *View) count(t tab) int {
	n := 0
	for _, j := range v.items {
		if inTab(t, j.Status) {
			n++
		}
	}
	return n
}

// Summary implements ui.Summarizer for the shell's crumb line.
func (v *View) Summary(width int) string {
	if width <= 0 || !v.loaded {
		return ""
	}
	part := func(icon string, n int, st model.Status) string {
		s := fmt.Sprintf("%s %d", icon, n)
		if n == 0 {
			return theme.Dim.Render(s)
		}
		return theme.StatusStyle(st).Render(s)
	}
	out := fmt.Sprintf("%s   %s  %s  %s",
		theme.Dim.Render(fmt.Sprintf("last %d jobs", len(v.items))),
		part("✕", v.count(tabFailed), model.StatusFailed),
		part("◐", v.count(tabRunning), model.StatusRunning),
		part("○", v.count(tabPending), model.StatusPending),
	)
	return ansi.Truncate(out, width, "")
}

func (v *View) visible() []model.ProjectJob {
	q := strings.ToLower(v.search.Query())
	var out []model.ProjectJob
	for _, j := range v.items {
		if !inTab(v.tab, j.Status) {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(j.Name+" "+j.Ref+" "+j.Stage), q) {
			continue
		}
		out = append(out, j)
	}
	return out
}

func (v *View) selected() (model.ProjectJob, bool) {
	vis := v.visible()
	if v.cur.Sel < 0 || v.cur.Sel >= len(vis) {
		return model.ProjectJob{}, false
	}
	return vis[v.cur.Sel], true
}

// Update handles poller results, ticks and keys.
func (v *View) Update(msg tea.Msg) (ui.View, tea.Cmd) {
	if v.dl.Update(msg) {
		return v, nil
	}
	switch m := msg.(type) {
	case LoadedMsg:
		if m.Key != v.key() {
			return v, nil
		}
		selID := -1
		if j, ok := v.selected(); ok {
			selID = j.ID
		}
		v.items, v.loaded, v.err = m.Items, true, nil
		for i, j := range v.visible() {
			if j.ID == selID {
				v.cur.Sel = i
				break
			}
		}
		v.cur.Clamp(len(v.visible()))
	case poller.ErrMsg:
		if m.Key == v.key() {
			v.err = m.Err
		}
	case ui.TickMsg:
		v.frame = m.Frame
	case tea.KeyMsg:
		switch {
		case v.dl.Active():
			return v, v.dl.Key(m)
		case v.pending.Active():
			return v, v.pending.Key(m)
		case v.playForm != nil:
			return v, v.playFormKey(m)
		case v.search.Active():
			v.searchKey(m)
			return v, nil
		default:
			return v, v.listKey(m)
		}
	}
	return v, nil
}

func (v *View) listKey(m tea.KeyMsg) tea.Cmd {
	// g opens the graph here, so it is not the cursor's "top" key.
	if k := m.String(); k != "g" && v.cur.Move(k, len(v.visible()), 0) {
		return nil
	}
	switch m.String() {
	case "1", "2", "3", "4", "5":
		v.tab = tab(m.String()[0] - '1')
		v.cur.Sel = 0
	case "/":
		v.search.Start()
	case "enter":
		return v.openLog()
	case "g":
		return v.openGraph()
	case "d":
		return v.openDownload()
	case "r":
		return v.startRetry()
	case "c":
		return v.startCancel()
	case "p":
		return v.startPlay()
	case "esc":
		v.search.Set("")
		v.cur.Clamp(len(v.visible()))
	}
	return nil
}

func (v *View) searchKey(m tea.KeyMsg) {
	switch v.search.Key(m) {
	case listview.Cleared, listview.Edited:
		v.cur.Sel = 0
	case listview.Down:
		v.cur.Move("j", len(v.visible()), 0)
	case listview.Up:
		v.cur.Move("k", len(v.visible()), 0)
	}
}

// openLog pushes the log of the selected job.
func (v *View) openLog() tea.Cmd {
	j, ok := v.selected()
	if !ok {
		return nil
	}
	lv := joblog.New(v.deps, v.deps.Project, j.ID, j.Name)
	return func() tea.Msg { return ui.PushMsg{View: lv} }
}

// openDownload opens the artifact dialog for the selected row; a read, so read-only may use it.
func (v *View) openDownload() tea.Cmd {
	j, ok := v.selected()
	if !ok && !filedialog.Busy(v.deps) { // an empty tab still offers to cancel a download
		return nil
	}
	return v.dl.Open(v.deps, filedialog.Artifacts(v.deps, filedialog.Target{
		Project: v.deps.Project, JobName: j.Name, JobID: j.ID, Status: j.Status, Bridge: j.Bridge,
	}))
}

// openGraph pushes the pipeline graph of the selected job's pipeline.
func (v *View) openGraph() tea.Cmd {
	j, ok := v.selected()
	if !ok {
		return nil
	}
	if j.PipelineIID == 0 {
		return ui.Toast("job has no pipeline")
	}
	gv := pipeline.New(v.deps, v.deps.Project, j.PipelineIID)
	return func() tea.Msg { return ui.PushMsg{View: gv} }
}

// target returns the selected job for a write action. When it cannot be used
// the returned command (a toast, or nil) is the whole answer and ok is false.
func (v *View) target(allowed func(model.ProjectJob) bool, adjective string) (j model.ProjectJob, cmd tea.Cmd, ok bool) {
	if !v.deps.CanWrite {
		return j, ui.ReadOnlyToast(), false
	}
	j, found := v.selected()
	if !found {
		return j, nil, false
	}
	if !allowed(j) {
		return j, ui.Toast(fmt.Sprintf("job %s is not %s", j.Name, adjective)), false
	}
	return j, nil, true
}

// confirmJob asks "<verb> job <name> (#id)?" and runs call when confirmed.
func (v *View) confirmJob(j model.ProjectJob, verb, past, action string, call func(ctx context.Context, id int) error) {
	v.pending.Ask(modal.NewConfirm(verb+" job", fmt.Sprintf("%s job %s (#%d)?", verb, j.Name, j.ID)), func() tea.Cmd {
		return ui.WriteAction(action, past+" job "+j.Name, func(ctx context.Context) error { return call(ctx, j.ID) })
	})
}

func (v *View) startRetry() tea.Cmd {
	j, cmd, ok := v.target(func(j model.ProjectJob) bool { return j.Retryable }, "retryable")
	if !ok {
		return cmd
	}
	project, client := v.deps.Project, v.deps.Client
	v.confirmJob(j, "Retry", "retried", telemetry.ActionRetryJob, func(ctx context.Context, id int) error {
		_, err := client.RetryJob(ctx, project, id)
		return err
	})
	return nil
}

func (v *View) startCancel() tea.Cmd {
	j, cmd, ok := v.target(func(j model.ProjectJob) bool { return j.Cancelable }, "cancelable")
	if !ok {
		return cmd
	}
	project, client := v.deps.Project, v.deps.Client
	v.confirmJob(j, "Cancel", "canceled", telemetry.ActionCancelJob, func(ctx context.Context, id int) error {
		_, err := client.CancelJob(ctx, project, id)
		return err
	})
	return nil
}

func (v *View) startPlay() tea.Cmd {
	j, cmd, ok := v.target(func(j model.ProjectJob) bool { return j.Playable }, "playable")
	if !ok {
		return cmd
	}
	f := form.New("Play job "+j.Name, nil, true)
	f.SubmitLabel = "Play"
	f.Warning = j.ManualConfirm
	v.playForm, v.playJob = f, j
	return nil
}

func (v *View) playFormKey(m tea.KeyMsg) tea.Cmd {
	submitted, canceled := v.playForm.Update(m)
	if canceled {
		v.playForm = nil
		return nil
	}
	if !submitted {
		return nil
	}
	_, vars, err := v.playForm.Values()
	if err != nil {
		return nil
	}
	j := v.playJob
	v.playForm = nil
	if j.ManualConfirm != "" {
		body := fmt.Sprintf("Play job %s?", j.Name)
		if len(vars) > 0 {
			body = fmt.Sprintf("Play job %s with %d variable(s)?", j.Name, len(vars))
		}
		c := modal.NewConfirm("Confirm play", body)
		c.Warning = j.ManualConfirm
		c.ConfirmLabel = "Play"
		v.pending.Ask(c, func() tea.Cmd { return v.runPlay(j, vars) })
		return nil
	}
	return v.runPlay(j, vars)
}

func (v *View) runPlay(j model.ProjectJob, vars []model.Variable) tea.Cmd {
	project, client := v.deps.Project, v.deps.Client
	copied := append([]model.Variable(nil), vars...)
	return ui.WriteAction(telemetry.ActionPlayJob, "played job "+j.Name, func(ctx context.Context) error {
		_, err := client.PlayJob(ctx, project, j.ID, copied)
		return err
	})
}

// allowedFailure reports a failed job that does not fail its pipeline.
func allowedFailure(j model.ProjectJob) bool {
	return j.Status == model.StatusFailed && j.AllowFailure
}

func statusLabel(j model.ProjectJob) string {
	switch j.Status {
	case model.StatusSuccess:
		return "passed"
	case model.StatusFailed:
		if j.AllowFailure {
			return "failed*"
		}
		return "failed"
	case model.StatusPending, model.StatusWaitingForResource, model.StatusPreparing, model.StatusScheduled:
		return "pending"
	}
	return string(j.Status)
}

// statusStyle draws allowed failures in Pending instead of Fail.
func statusStyle(j model.ProjectJob) lipgloss.Style {
	if allowedFailure(j) {
		return theme.StatusStyle(model.StatusPending)
	}
	return theme.StatusStyle(j.Status)
}

func statusIcon(j model.ProjectJob, frame int) string {
	if allowedFailure(j) {
		return "○"
	}
	return theme.StatusIcon(j.Status, frame)
}

// reason is the REASON cell text and style.
func reason(j model.ProjectJob) (string, lipgloss.Style) {
	switch {
	case allowedFailure(j):
		return "allowed failure", theme.StatusStyle(model.StatusPending)
	case j.Status == model.StatusFailed && j.FailureReason != "":
		return strings.ReplaceAll(j.FailureReason, "_", " "), theme.StatusStyle(model.StatusFailed)
	}
	return "-", theme.Dim
}

// elapsed is the job duration; running jobs show live elapsed time.
func (v *View) elapsed(j model.ProjectJob) time.Duration {
	if j.Status == model.StatusRunning && !j.StartedAt.IsZero() {
		return max(v.now().Sub(j.StartedAt), 0)
	}
	return j.Duration
}

func pipelineLabel(j model.ProjectJob) string {
	if j.PipelineIID == 0 {
		return "-"
	}
	return fmt.Sprintf("#%d", j.PipelineIID)
}

func runnerLabel(j model.ProjectJob) string {
	if j.Runner == "" {
		return "-"
	}
	return j.Runner
}

func (v *View) row(j model.ProjectJob, selected bool, l table.Layout) string {
	bg, marker := listview.RowStyle(selected)
	plain := bg(lipgloss.NewStyle())
	text, rs := reason(j)
	cells := []string{
		colStatus:   bg(statusStyle(j)).Render(statusIcon(j, v.frame) + " " + statusLabel(j)),
		colJob:      bg(lipgloss.NewStyle().Bold(true)).Render(j.Name),
		colStage:    bg(theme.Dim).Render(j.Stage),
		colPipeline: plain.Render(pipelineLabel(j)),
		colRef:      bg(theme.Accent2).Render(textfmt.MRRef(j.Ref)),
		colReason:   bg(rs).Render(text),
		colRunner:   bg(theme.Dim).Render(runnerLabel(j)),
		colDur:      plain.Render(textfmt.Clock(v.elapsed(j))),
		colQueued:   bg(theme.Dim).Render(textfmt.Clock(j.QueuedDuration)),
		colAge:      bg(theme.Dim).Render(textfmt.Ago(v.now(), j.CreatedAt, "-", false)),
	}
	if j.Status == model.StatusRunning {
		cells[colDur] = bg(theme.StatusStyle(model.StatusRunning)).Render(textfmt.Clock(v.elapsed(j)))
	}
	return bg(theme.Accent).Render(marker) + l.RowStyled(cells, colGap, plain)
}

// tabLine renders the status tabs with the key hint on the right.
func (v *View) tabLine(width int) string {
	if v.search.Active() {
		return v.search.Line(width)
	}
	sel := lipgloss.NewStyle().Background(theme.ColorSelected)
	names, statuses := tabNames(), tabStatus()
	parts := make([]string, tabCount)
	for t := range tabCount {
		name, n := names[t], fmt.Sprint(v.count(t))
		if t == v.tab {
			parts[t] = sel.Render(" ") + theme.Accent.Bold(true).Background(theme.ColorSelected).Render(name) +
				sel.Render(" ") + theme.StatusStyle(statuses[t]).Bold(true).Background(theme.ColorSelected).Render(n) + sel.Render(" ")
		} else {
			parts[t] = theme.Dim.Background(theme.ColorSelected).Render(" " + name + " " + n + " ")
		}
	}
	right := chip.Legend([2]string{"1-5", "status"}, [2]string{"/", "search"})
	if q := v.search.Query(); q != "" {
		right = theme.Dim.Render("filter ") + theme.Accent.Render(textsafe.Text(q)) + "  " + right
	}
	return textfmt.JoinLR(strings.Join(parts, " "), right, width)
}

// emptyText words an empty body: the query, or the tab that has no jobs.
func (v *View) emptyText() string {
	if q := v.search.Query(); q != "" {
		return "no jobs match " + q
	}
	return fmt.Sprintf("no %s jobs in the last %d", tabNames()[v.tab], len(v.items))
}

// View renders the tabs, the list and the detail box.
func (v *View) View(width, height int) string {
	vis := v.visible()
	_, haveSel := v.selected()
	showBox := height >= chromeLines+1 && width >= minDetailW && (haveSel || v.err != nil) // an empty tab has nothing to detail
	rows := max(height-2, 0)
	if showBox {
		rows = height - chromeLines
	}
	cols := columns()
	layout := table.Compute(cols, max(width-listview.MarkerWidth, 0), colGap)
	lines := []string{v.tabLine(width), listview.Header(layout, cols, width)}
	lines = append(lines, listview.Body(listview.Spec{
		Loaded: v.loaded, Err: v.err, ErrText: ui.ErrText, What: "jobs",
		Empty: v.emptyText(), NoMatch: v.emptyText(),
		Total: len(v.items), Rows: rows, Sel: v.cur.Sel, N: len(vis),
		Row: func(i int, sel bool) string { return v.row(vis[i], sel, layout) },
	}, width)...)
	if showBox {
		lines = append(lines, "")
		lines = append(lines, v.detail(width)...)
	}
	if len(lines) > height {
		lines = lines[:max(height, 0)]
	}
	out := strings.Join(lines, "\n")
	switch {
	case v.dl.Active():
		return ui.Overlay(out, v.dl.View(width), width, height)
	case v.pending.Active():
		return ui.Overlay(out, v.pending.View(width), width, height)
	case v.playForm != nil:
		return ui.Overlay(out, v.playForm.View(width, height), width, height)
	}
	return out
}

// history renders the last runs of the same job on the same ref from the loaded rows,
// oldest first; it needs at least two runs.
func (v *View) history(j model.ProjectJob) string {
	var runs []model.ProjectJob
	for _, o := range v.items {
		if o.Name == j.Name && o.Ref == j.Ref && o.ID <= j.ID {
			runs = append(runs, o)
		}
	}
	if len(runs) < 2 {
		return theme.Dim.Render("—")
	}
	sort.SliceStable(runs, func(a, b int) bool { return runs[a].ID < runs[b].ID })
	if len(runs) > historyLen {
		runs = runs[len(runs)-historyLen:]
	}
	icons := make([]string, len(runs))
	for i, r := range runs {
		icons[i] = statusStyle(r).Render(statusIcon(r, v.frame))
	}
	return strings.Join(icons, " ")
}

func (v *View) detail(width int) []string {
	inner := max(width-4, 1)
	title := ""
	content := make([]string, detailLines)
	if j, ok := v.selected(); ok {
		title = fmt.Sprintf("%s · %s", j.Name, pipelineLabel(j))
		content = v.detailLines(j)
	}
	if v.err != nil {
		content[detailLines-1] = theme.Warn.Render("⚠ " + ui.ErrText(v.err))
	}
	top := "┌─ " + title + " "
	top = ansi.Truncate(top, max(width-2, 0), "…")
	top += strings.Repeat("─", max(width-ansi.StringWidth(top)-1, 0)) + "┐"
	box := func(s string) string {
		return theme.Border.Render("│ ") + textfmt.FitEllipsis(s, inner) + theme.Border.Render(" │")
	}
	out := []string{theme.Border.Render(top)}
	for _, c := range content {
		out = append(out, box(c))
	}
	return append(out, theme.Border.Render("└"+strings.Repeat("─", max(width-2, 0))+"┘"))
}

func kv(k, val string) string { return theme.Dim.Render(k+" ") + val }

func (v *View) detailLines(j model.ProjectJob) []string {
	pipe := kv("pipeline", pipelineLabel(j)+" "+textfmt.MRRef(j.Ref)) + "   " + kv("stage", j.Stage) + "   " + kv("runner", runnerLabel(j))
	switch j.Status {
	case model.StatusFailed:
		fail := j.FailureMessage
		style := theme.StatusStyle(model.StatusFailed)
		switch {
		case allowedFailure(j) && fail == "":
			fail, style = "allowed failure", theme.StatusStyle(model.StatusPending)
		case fail == "":
			fail = "no failure message"
			style = theme.Dim
		}
		return []string{kv("failure", style.Render(fail)), pipe, kv("history", v.history(j))}
	case model.StatusRunning:
		return []string{
			kv("running on", runnerLabel(j)+"   "+textfmt.Clock(v.elapsed(j))),
			kv("queued", textfmt.Clock(j.QueuedDuration)),
			kv("pipeline", pipelineLabel(j)+" "+textfmt.MRRef(j.Ref)+"   stage "+j.Stage),
		}
	}
	return []string{kv("status", statusLabel(j)), pipe, kv("history", v.history(j))}
}

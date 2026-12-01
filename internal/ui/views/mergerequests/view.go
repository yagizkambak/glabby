// Package mergerequests is the :mr module: the project's merge requests with
// approve, merge, rebase and draft actions.
package mergerequests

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
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/chip"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/form"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/listview"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/modal"
	stagestrip "gitlab.com/yagizkambak/glabby/internal/ui/components/stages"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/table"
	"gitlab.com/yagizkambak/glabby/internal/ui/textfmt"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
	"gitlab.com/yagizkambak/glabby/internal/ui/views/pipeline"
)

const (
	pollInterval = 15 * time.Second
	pageSize     = 50
	colGap       = 1
	maxDots      = 5 // approval dots shown before only the n/r count remains
	// detailLines is the framed detail box: border, five rows, border.
	detailLines = 7
	// chromeLines is the filter line, header, blank line and the detail box.
	chromeLines = 3 + detailLines
	minDetailW  = 5 // narrower than this the detail box is skipped
)

// Column indexes into columns().
const (
	colMR = iota
	colTitle
	colAuthor
	colSource
	colPipeline
	colApprovals
	colMerge
	colAge
)

// columns is ordered by importance for narrow terminals: SOURCE, AUTHOR and
// APPROVALS go first, then AGE; MR, MERGE, TITLE and PIPELINE are kept longest.
func columns() []table.Column {
	return []table.Column{
		colMR:        {Title: "MR", Min: 6, Priority: 10},
		colTitle:     {Title: "TITLE", Min: 24, Flex: 4, Priority: 8},
		colAuthor:    {Title: "AUTHOR", Min: 8, Max: 20, Flex: 1, Priority: 4},
		colSource:    {Title: "SOURCE", Min: 12, Max: 28, Flex: 2, Priority: 3},
		colPipeline:  {Title: "PIPELINE", Min: 11, Priority: 7},
		colApprovals: {Title: "APPROVALS", Min: 11, Priority: 5},
		colMerge:     {Title: "MERGE", Min: 14, Priority: 9},
		colAge:       {Title: "AGE", Min: 4, Priority: 6},
	}
}

// states is the cycle of the `S` key; "all" is the unfiltered state.
func states() []string { return []string{"open", "merged", "closed", "all"} }

// LoadedMsg carries a fresh page of merge requests for one subscription key.
type LoadedMsg struct {
	Key   poller.Key
	Items []model.MergeRequest
	More  bool // the project has more merge requests than one page
}

// approvedMsg records an approval or its withdrawal after the API said yes.
type approvedMsg struct {
	Scope    string
	IID      int
	Approved bool
}

// Module is the palette entry for the merge requests view.
func Module() ui.Module {
	return ui.Module{
		Name: "merge_requests", Alias: "mr", Description: "Merge requests", NeedsProject: true,
		New: func(d ui.Deps) ui.View { return newView(d, time.Now) },
	}
}

// View is the merge request list screen.
type View struct {
	deps   ui.Deps
	now    func() time.Time
	items  []model.MergeRequest
	more   bool
	loaded bool
	err    error
	cur    listview.Cursor
	width  int
	height int

	state, author, reviewer, label string
	query                          string // client-side search over title, branch and author
	input                          *prompt

	scopeSeen string
	jobs      []poller.Job
	jobKey    poller.Key

	pending      modal.Pending
	mergeForm    *form.Model
	mergeTarget  model.MergeRequest
	approvedByMe map[int]bool // approve/withdraw results the last page does not show yet
}

func newView(d ui.Deps, now func() time.Time) *View {
	return &View{deps: d, now: now, state: states()[0], approvedByMe: map[int]bool{}}
}

var (
	_ ui.View          = (*View)(nil)
	_ ui.InputCapturer = (*View)(nil)
	_ ui.Summarizer    = (*View)(nil)
)

// mergeKind classifies a merge request for the MERGE column and the summary.
type mergeKind int

const (
	kindReady mergeKind = iota
	kindRunning
	kindFailed
	kindConflict
	kindThreads
	kindDraft
	kindUnknown
	kindOther
)

func classify(mr model.MergeRequest) mergeKind {
	switch {
	case mr.Draft || mr.MergeStatus == "draft_status":
		return kindDraft
	}
	switch mr.MergeStatus {
	case "":
		return kindUnknown
	case "mergeable":
		return kindReady
	case "ci_still_running":
		return kindRunning
	case "ci_must_pass":
		return kindFailed
	case "conflict", "broken_status":
		return kindConflict
	case "discussions_not_resolved":
		return kindThreads
	}
	return kindOther
}

// style is the foreground of a kind; read at render time so theme changes apply.
func (k mergeKind) style() lipgloss.Style {
	switch k {
	case kindReady:
		return theme.OK
	case kindRunning:
		return theme.StatusStyle(model.StatusRunning)
	case kindFailed, kindConflict:
		return theme.StatusStyle(model.StatusFailed)
	case kindThreads, kindOther:
		return theme.Warn
	}
	return theme.Dim
}

func (k mergeKind) color() lipgloss.Color {
	switch k {
	case kindReady:
		return theme.ColorOK
	case kindRunning:
		return theme.ColorRunning
	case kindFailed, kindConflict:
		return theme.ColorFail
	case kindThreads, kindOther:
		return theme.ColorPending
	}
	return theme.ColorDim
}

// mergeLabel is the short MERGE cell text with its icon.
func mergeLabel(mr model.MergeRequest) string {
	switch k := classify(mr); k {
	case kindReady:
		return "✓ mergeable"
	case kindRunning:
		return theme.StatusIcon(model.StatusRunning, 0) + " ci running"
	case kindFailed:
		return "✕ ci failed"
	case kindConflict:
		return "✕ conflict"
	case kindThreads:
		return fmt.Sprintf("○ %d threads", mr.UnresolvedThreads)
	case kindDraft:
		return "⊘ draft"
	case kindUnknown:
		return "-"
	}
	return "○ " + humanize(mr.MergeStatus)
}

func humanize(s string) string {
	return strings.ReplaceAll(s, "_", " ")
}

// blockedBy explains why a merge request cannot be merged yet; "" when it can
// or when the merge status is unknown.
func blockedBy(mr model.MergeRequest) string {
	switch classify(mr) {
	case kindReady, kindUnknown:
		return ""
	case kindRunning:
		return "pipeline still running"
	case kindFailed:
		return "pipeline must succeed"
	case kindConflict:
		return "merge conflicts"
	case kindThreads:
		return fmt.Sprintf("%d unresolved threads", mr.UnresolvedThreads)
	case kindDraft:
		return "draft"
	}
	return humanize(mr.MergeStatus)
}

// Summary implements ui.Summarizer for the shell's crumb line.
func (v *View) Summary(width int) string {
	if width <= 0 || !v.loaded {
		return ""
	}
	var ready, running, failed, draft int
	for _, mr := range v.items {
		switch classify(mr) {
		case kindReady:
			ready++
		case kindRunning:
			running++
		case kindFailed, kindConflict:
			failed++
		case kindDraft:
			draft++
		}
	}
	count := func(icon string, n int, k mergeKind) string {
		s := fmt.Sprintf("%s %d", icon, n)
		if n == 0 {
			return theme.Dim.Render(s)
		}
		return k.style().Render(s)
	}
	word := v.state
	if word == "all" {
		word = "total"
	}
	n := fmt.Sprint(len(v.items))
	if v.more {
		n += "+"
	}
	out := fmt.Sprintf("%s   %s  %s  %s  %s",
		theme.Dim.Render(fmt.Sprintf("%s %s", n, word)),
		count("✓", ready, kindReady), count("◐", running, kindRunning),
		count("✕", failed, kindFailed), count("◌", draft, kindDraft),
	)
	return ansi.Truncate(out, width, "")
}

// scope identifies context and project; filters are part of the key.
func (v *View) scope() string { return v.deps.Context.Name + "@" + v.deps.Project }

func (v *View) key() poller.Key {
	return poller.Key(fmt.Sprintf("mrs:%s:%s:%s:%s:%s", v.scope(), v.state, v.author, v.reviewer, v.label))
}

func (v *View) reset() {
	v.items, v.more, v.loaded, v.err, v.cur.Sel = nil, false, false, nil, 0
}

// syncScope drops loaded data when the project changed.
func (v *View) syncScope() {
	if v.scopeSeen != "" && v.scopeSeen != v.scope() {
		v.reset()
		v.approvedByMe = map[int]bool{}
	}
	v.scopeSeen = v.scope()
}

// Init has nothing to do: the poller fetches immediately.
func (v *View) Init() tea.Cmd { return nil }

// Title is the crumb label.
func (v *View) Title() string { return "merge requests" }

// CapturingInput reports whether a prompt, the merge form or a modal has focus.
func (v *View) CapturingInput() bool {
	return v.input != nil || v.pending.Active() || v.mergeForm != nil
}

// Hints lists the keys for the hints bar.
func (v *View) Hints() []ui.Hint {
	switch {
	case v.mergeForm != nil:
		return []ui.Hint{{Key: "ctrl+s", Label: "merge"}, {Key: "esc", Label: "cancel"}}
	case v.pending.Active():
		return []ui.Hint{{Key: "y/enter", Label: "confirm"}, {Key: "n/esc", Label: "cancel"}}
	case v.input != nil:
		return []ui.Hint{{Key: "enter", Label: "apply"}, {Key: "esc", Label: "cancel"}}
	}
	ro := !v.deps.CanWrite
	return []ui.Hint{
		{Key: "j/k", Label: "move"},
		{Key: "/", Label: "search"},
		{Key: "enter", Label: "pipeline"},
		{Key: "a", Label: "approve", Disabled: ro},
		{Key: "u", Label: "unapprove", Disabled: ro},
		{Key: "m", Label: "merge", Disabled: ro},
		{Key: "b", Label: "rebase", Disabled: ro},
		{Key: "d", Label: "draft", Disabled: ro},
		{Key: "S", Label: "state"},
		{Key: "A/V/L", Label: "author/reviewer/label"},
	}
}

// Subscriptions returns the single polling job, stable while the filters are.
func (v *View) Subscriptions() []poller.Job {
	key := v.key()
	if v.jobs != nil && v.jobKey == key {
		return v.jobs
	}
	v.jobKey = key
	opt := gitlab.ListMergeRequestsOptions{
		State: v.state, Author: v.author, Reviewer: v.reviewer, Label: v.label, First: pageSize,
	}
	project, client := v.deps.Project, v.deps.Client
	v.jobs = []poller.Job{{
		Key:      key,
		Interval: pollInterval,
		Fetch: func(ctx context.Context) (tea.Msg, bool, error) {
			page, err := client.ListMergeRequests(ctx, project, opt)
			if err != nil {
				return nil, false, err
			}
			return LoadedMsg{Key: key, Items: page.Items, More: page.Next != ""}, false, nil
		},
	}}
	return v.jobs
}

func (v *View) visible() []model.MergeRequest {
	if v.query == "" {
		return v.items
	}
	q := strings.ToLower(v.query)
	var out []model.MergeRequest
	for _, mr := range v.items {
		if strings.Contains(strings.ToLower(mr.Title+" "+mr.Source+" "+mr.Author+" !"+fmt.Sprint(mr.IID)), q) {
			out = append(out, mr)
		}
	}
	return out
}

func (v *View) selected() (model.MergeRequest, bool) {
	vis := v.visible()
	if v.cur.Sel < 0 || v.cur.Sel >= len(vis) {
		return model.MergeRequest{}, false
	}
	return vis[v.cur.Sel], true
}

// Update handles poller results, resizes and keys.
func (v *View) Update(msg tea.Msg) (ui.View, tea.Cmd) {
	v.syncScope()
	switch m := msg.(type) {
	case LoadedMsg:
		if m.Key == v.key() {
			v.onLoaded(m)
		}
	case approvedMsg:
		if m.Scope == v.scope() {
			v.approvedByMe[m.IID] = m.Approved
		}
	case poller.ErrMsg:
		if m.Key == v.key() {
			v.err = m.Err
		}
	case ui.ResizeMsg:
		v.width, v.height = m.Width, m.Height
	case tea.KeyMsg:
		return v, v.routeKey(m)
	}
	return v, nil
}

// onLoaded stores a fresh page and keeps the cursor on the same merge request.
func (v *View) onLoaded(m LoadedMsg) {
	selIID := -1
	if mr, ok := v.selected(); ok {
		selIID = mr.IID
	}
	v.items, v.more, v.loaded, v.err = m.Items, m.More, true, nil
	// an override stays until the server's answer agrees with it (servers
	// without approvedBy never say, so the override must survive polls)
	for _, it := range m.Items {
		if on, ok := v.approvedByMe[it.IID]; ok && it.ApprovedByMe == on {
			delete(v.approvedByMe, it.IID)
		}
	}
	for i, mr := range v.visible() {
		if mr.IID == selIID {
			v.cur.Sel = i
			break
		}
	}
	v.cur.Clamp(len(v.visible()))
}

func (v *View) routeKey(m tea.KeyMsg) tea.Cmd {
	switch {
	case v.mergeForm != nil:
		return v.formKey(m)
	case v.pending.Active():
		return v.pending.Key(m)
	case v.input != nil:
		return v.inputKey(m)
	}
	return v.listKey(m)
}

func (v *View) listKey(m tea.KeyMsg) tea.Cmd {
	if v.cur.Move(m.String(), len(v.visible()), 0) {
		return nil
	}
	switch m.String() {
	case "/":
		v.input = &prompt{label: "/", buf: v.query, orig: v.query}
	case "A":
		v.input = &prompt{label: "author", buf: v.author}
	case "V":
		v.input = &prompt{label: "reviewer", buf: v.reviewer}
	case "L":
		v.input = &prompt{label: "label", buf: v.label}
	case "S":
		v.cycleState()
	case "esc":
		v.query = ""
		v.cur.Clamp(len(v.visible()))
	case "enter":
		return v.openPipeline()
	case "a":
		return v.startApprove(false)
	case "u":
		return v.startApprove(true)
	case "m":
		return v.startMerge()
	case "b":
		return v.startRebase()
	case "d":
		return v.startDraft()
	}
	return nil
}

func (v *View) cycleState() {
	cycle := states()
	for i, s := range cycle {
		if s == v.state {
			v.state = cycle[(i+1)%len(cycle)]
			break
		}
	}
	v.reset()
}

// pipelineNum is the number shown for a pipeline: its project IID, else its ID.
func pipelineNum(p *model.Pipeline) int {
	if p.IID > 0 {
		return p.IID
	}
	return p.ID
}

// openPipeline pushes the head pipeline graph of the selected merge request.
func (v *View) openPipeline() tea.Cmd {
	mr, ok := v.selected()
	if !ok {
		return nil
	}
	if mr.Pipeline == nil || mr.Pipeline.IID <= 0 {
		return ui.Toast("no pipeline")
	}
	nv := pipeline.New(v.deps, v.deps.Project, mr.Pipeline.IID)
	return func() tea.Msg { return ui.PushMsg{View: nv} }
}

// write asks for confirmation, then runs call off the UI goroutine and reports
// the outcome; a refresh (and the optional after message) follows only on success.
func (v *View) write(title, body, done string, after tea.Msg, call func(ctx context.Context) error) {
	v.ask(modal.NewConfirm(title, body), done, after, call)
}

// ask is write with a prepared dialog.
func (v *View) ask(c *modal.Confirm, done string, after tea.Msg, call func(ctx context.Context) error) {
	v.pending.Ask(c, func() tea.Cmd { return ui.WriteAction(telemetry.ActionMergeRequest, done, call, afterMsgs(after)...) })
}

// target returns the selected merge request for a write action. When there is
// none to act on, the returned command (a toast, or nil) is the whole answer.
func (v *View) target() (model.MergeRequest, tea.Cmd, bool) {
	if !v.deps.CanWrite {
		return model.MergeRequest{}, ui.ReadOnlyToast(), false
	}
	mr, ok := v.selected()
	return mr, nil, ok
}

// afterMsgs turns the optional follow-up message into WriteCmd's variadic form.
func afterMsgs(after tea.Msg) []tea.Msg {
	if after == nil {
		return nil
	}
	return []tea.Msg{after}
}

// startApprove approves, or withdraws the current user's approval (`a` toggles
// from ApprovedByMe; `u` always unapproves).
func (v *View) startApprove(unapprove bool) tea.Cmd {
	mr, cmd, ok := v.target()
	if !ok {
		return cmd
	}
	project, client, iid, scope := v.deps.Project, v.deps.Client, mr.IID, v.scope()
	if unapprove || v.isApprovedByMe(mr) {
		v.write("Unapprove merge request", fmt.Sprintf("Unapprove !%d (%s)?", iid, mr.Title), fmt.Sprintf("unapproved !%d", iid), approvedMsg{Scope: scope, IID: iid, Approved: false},
			func(ctx context.Context) error { return client.UnapproveMergeRequest(ctx, project, iid) })
		return nil
	}
	v.write("Approve merge request", fmt.Sprintf("Approve !%d (%s)?", iid, mr.Title), fmt.Sprintf("approved !%d", iid), approvedMsg{Scope: scope, IID: iid, Approved: true},
		func(ctx context.Context) error { return client.ApproveMergeRequest(ctx, project, iid) })
	return nil
}

// isApprovedByMe is the server's answer, overridden by an approval or
// withdrawal made since the last page arrived.
func (v *View) isApprovedByMe(mr model.MergeRequest) bool {
	if on, ok := v.approvedByMe[mr.IID]; ok {
		return on
	}
	return mr.ApprovedByMe
}

func (v *View) startRebase() tea.Cmd {
	mr, cmd, ok := v.target()
	if !ok {
		return cmd
	}
	project, client, iid := v.deps.Project, v.deps.Client, mr.IID
	v.write("Rebase merge request", fmt.Sprintf("Rebase !%d (%s) onto %s?", iid, textsafe.Ident(mr.Source), textsafe.Ident(mr.Target)), fmt.Sprintf("rebase of !%d started", iid), nil,
		func(ctx context.Context) error { return client.RebaseMergeRequest(ctx, project, iid) })
	return nil
}

func (v *View) startDraft() tea.Cmd {
	mr, cmd, ok := v.target()
	if !ok {
		return cmd
	}
	project, client, iid, draft := v.deps.Project, v.deps.Client, mr.IID, !mr.Draft
	title, body, done := "Mark as draft", fmt.Sprintf("Mark !%d as draft?", iid), fmt.Sprintf("!%d is now a draft", iid)
	if !draft {
		title, body, done = "Mark as ready", fmt.Sprintf("Mark !%d as ready?", iid), fmt.Sprintf("!%d is ready", iid)
	}
	v.write(title, body, done, nil, func(ctx context.Context) error {
		return client.SetMergeRequestDraft(ctx, project, iid, draft)
	})
	return nil
}

// ago is the short age: "now", "4m", "2h", "3d".
func (v *View) ago(t time.Time) string { return textfmt.Ago(v.now(), t, "-", false) }

// agoText is the detail-line form: "4m ago", but plain "now" and "-".
func (v *View) agoText(t time.Time) string { return textfmt.Ago(v.now(), t, "-", true) }

func pipelineLabel(s model.Status) string {
	switch s {
	case model.StatusSuccess:
		return "passed"
	case model.StatusPending, model.StatusWaitingForResource, model.StatusPreparing, model.StatusScheduled:
		return "pending"
	}
	return string(s)
}

// approvalCell is `●○ n/r`: a dot per approval given (OK), per one missing (Dim).
// When needed is negative (server lacks approvalsRequired), only given approvals
// are shown (`●● n`, or `-` when none).
func approvalCell(given, needed int, bg func(lipgloss.Style) lipgloss.Style) string {
	if given <= 0 && needed <= 0 {
		return bg(theme.Dim).Render("-")
	}
	dots := max(given, needed)
	var b strings.Builder
	for i := range min(dots, maxDots) {
		if i < given {
			b.WriteString(bg(theme.OK).Render("●"))
		} else {
			b.WriteString(bg(theme.Dim).Render("○"))
		}
	}
	count := fmt.Sprintf(" %d/%d", given, needed)
	if needed < 0 {
		count = fmt.Sprintf(" %d", given)
	}
	b.WriteString(bg(lipgloss.NewStyle()).Render(count))
	return b.String()
}

func (v *View) row(mr model.MergeRequest, selected bool, l table.Layout) string {
	bg, marker := listview.RowStyle(selected)
	plain := bg(lipgloss.NewStyle())
	pipe := bg(theme.Dim).Render("-")
	if mr.Pipeline != nil {
		pipe = bg(theme.StatusStyle(mr.Pipeline.Status)).Render(theme.StatusIcon(mr.Pipeline.Status, 0) + " " + pipelineLabel(mr.Pipeline.Status))
	}
	cells := []string{
		colMR:        bg(theme.Accent2).Render(fmt.Sprintf("!%d", mr.IID)),
		colTitle:     plain.Render(mr.Title),
		colAuthor:    plain.Render(mr.Author),
		colSource:    bg(theme.Dim).Render(mr.Source),
		colPipeline:  pipe,
		colApprovals: approvalCell(mr.ApprovalsGiven, mr.ApprovalsNeeded, bg),
		colMerge:     bg(classify(mr).style()).Render(mergeLabel(mr)),
		colAge:       bg(theme.Dim).Render(v.ago(mr.UpdatedAt)),
	}
	return bg(theme.Accent).Render(marker) + l.RowStyled(cells, colGap, plain)
}

func anyOr(s string) (string, bool) {
	if s == "" {
		return "any", false
	}
	return s, true
}

func (v *View) filterLine(width int) string {
	if v.input != nil {
		return textfmt.Fit(theme.Accent.Render(v.input.label+" ")+textsafe.Text(v.input.buf)+theme.Accent.Render("█"), width)
	}
	anyChip := func(k, val string) string {
		s, set := anyOr(val)
		return chip.Render(k, s, set)
	}
	search := ""
	if v.query != "" {
		search = "  " + chip.Render("search", v.query, true)
	}
	left := strings.Join([]string{
		chip.Render("state", v.state, v.state != "all"),
		anyChip("author", v.author), anyChip("reviewer", v.reviewer), anyChip("label", v.label),
	}, "  ") + search
	right := chip.Legend([2]string{"/", "search"})
	return textfmt.JoinLR(left, right, width)
}

// View renders the filter line, the list and the detail box.
func (v *View) View(width, height int) string {
	vis := v.visible()
	showBox := height >= chromeLines+1 && width >= minDetailW
	rows := max(height-2, 0)
	if showBox {
		rows = height - chromeLines
	}
	cols := columns()
	layout := table.Compute(cols, max(width-listview.MarkerWidth, 0), colGap)
	lines := []string{v.filterLine(width), listview.Header(layout, cols, width)}
	lines = append(lines, listview.Body(listview.Spec{
		Loaded: v.loaded, Err: v.err, ErrText: ui.ErrText, What: "merge requests",
		Empty:   "no " + v.stateWord() + "merge requests for " + v.deps.Project,
		NoMatch: "no merge requests match " + textsafe.Text(v.query),
		Total:   len(v.items), Rows: rows, Sel: v.cur.Sel, N: len(vis),
		Row: func(i int, sel bool) string { return v.row(vis[i], sel, layout) },
	}, width)...)
	if showBox {
		lines = append(lines, v.statusLine(width))
		lines = append(lines, v.detail(vis, width)...)
	}
	if len(lines) > height {
		lines = lines[:max(height, 0)]
	}
	out := strings.Join(lines, "\n")
	switch {
	case v.mergeForm != nil:
		return ui.Overlay(out, v.mergeForm.View(width, height), width, height)
	case v.pending.Active():
		return ui.Overlay(out, v.pending.View(width), width, height)
	}
	return out
}

func (v *View) stateWord() string {
	if v.state == "all" {
		return ""
	}
	return v.state + " "
}

// statusLine is the blank separator; it carries a poll error once rows exist.
func (v *View) statusLine(width int) string {
	switch {
	case v.err != nil && v.loaded:
		return theme.Warn.Render(ansi.Truncate("⚠ "+ui.ErrText(v.err), width, "…"))
	case v.more:
		return theme.Dim.Render(ansi.Truncate(fmt.Sprintf("showing the latest %d of more merge requests", len(v.items)), width, "…"))
	}
	return ""
}

func (v *View) detail(vis []model.MergeRequest, width int) []string {
	inner := max(width-4, 1)
	var title string
	rows := make([]string, 5)
	if v.cur.Sel < len(vis) {
		mr := vis[v.cur.Sel]
		title = fmt.Sprintf("!%d · %s · updated %s", mr.IID, mr.Author, v.agoText(mr.UpdatedAt))
		k := classify(mr)
		pill := lipgloss.NewStyle().Background(k.color()).Foreground(theme.ColorOnAccent).Bold(true).Render(" " + mergeLabel(mr) + " ")
		rows[0] = pill + " " + lipgloss.NewStyle().Bold(true).Render(mr.Title)

		kv := func(key, val string) string { return theme.Dim.Render(fmt.Sprintf("%-9s ", key)) + val }
		changes := fmt.Sprintf("+%d −%d · %d files", mr.Additions, mr.Deletions, mr.Files)
		rows[1] = kv("branch", mr.Source+" → "+mr.Target) + "   " + kv("changes", changes)

		none := func(s lipgloss.Style) lipgloss.Style { return s }
		pipe := theme.Dim.Render("none")
		if p := mr.Pipeline; p != nil {
			pipe = theme.StatusStyle(p.Status).Render(pipelineLabel(p.Status)) + " " + theme.Dim.Render(fmt.Sprintf("#%d", pipelineNum(p))) + "  " + stagestrip.Render(p.Stages, 0, 0, none)
		}
		approvals := approvalCell(mr.ApprovalsGiven, mr.ApprovalsNeeded, none)
		if len(mr.ApprovedBy) > 0 {
			approvals += " " + theme.Dim.Render("("+strings.Join(mr.ApprovedBy, ", ")+")")
		}
		rows[2] = kv("pipeline", pipe) + "   " + kv("approvals", approvals)

		switch reason := blockedBy(mr); {
		case reason != "":
			rows[3] = kv("blocked by", theme.Warn.Render(reason))
		case k == kindReady:
			rows[3] = theme.OK.Render("— ready to merge")
		case k == kindUnknown:
			rows[3] = kv("merge", theme.Dim.Render("-"))
		default:
			rows[3] = kv("blocked by", theme.Dim.Render("-"))
		}
		var chips []string
		for _, l := range mr.Labels {
			chips = append(chips, theme.Selected.Render(" "+l+" "))
		}
		if len(chips) == 0 {
			chips = []string{theme.Dim.Render("none")}
		}
		rows[4] = kv("labels", strings.Join(chips, " "))
	}
	top := "┌─ " + title + " "
	top += strings.Repeat("─", max(width-ansi.StringWidth(top)-1, 0)) + "┐"
	top = ansi.Truncate(top, width, "")
	box := func(s string) string {
		return theme.Border.Render("│ ") + textfmt.Fit(s, inner) + theme.Border.Render(" │")
	}
	out := []string{theme.Border.Render(top)}
	for _, r := range rows {
		out = append(out, box(r))
	}
	return append(out, theme.Border.Render("└"+strings.Repeat("─", max(width-2, 0))+"┘"))
}

// Package pipelines is the :pipelines module: the live pipeline list.
package pipelines

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode"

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
	"gitlab.com/yagizkambak/glabby/internal/ui/components/listview"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/modal"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/stages"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/table"
	"gitlab.com/yagizkambak/glabby/internal/ui/textfmt"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
	"gitlab.com/yagizkambak/glabby/internal/ui/views/newpipeline"
	"gitlab.com/yagizkambak/glabby/internal/ui/views/pipeline"
)

const (
	minPage    = 20
	maxPage    = 100
	minDetailW = 5 // narrower than this the detail box is skipped
	// chrome: filter line, header, count line and the 5-line detail box.
	chromeLines = 8
)

// Column indexes into columns().
const (
	colStatus = iota
	colID
	colRef
	colTitle
	colSHA
	colAuthor
	colSource
	colStages
	colDuration
	colCreated
)

const colGap = 1

// columns returns the table columns; STAGES is as wide as the widest row's mini-graph.
func columns(items []model.Pipeline) []table.Column {
	stagesMin := 9
	for _, p := range items {
		stagesMin = max(stagesMin, 2*len(p.Stages)-1)
	}
	return []table.Column{
		colStatus:   {Title: "STATUS", Min: 12, Priority: 10},
		colID:       {Title: "PIPELINE", Min: 12, Priority: 9},
		colRef:      {Title: "REF", Min: 10, Max: 32, Flex: 1, Priority: 8},
		colTitle:    {Title: "TITLE", Min: 20, Flex: 3, Priority: 1},
		colSHA:      {Title: "COMMIT", Min: 9, Priority: 4},
		colAuthor:   {Title: "AUTHOR", Min: 8, Max: 20, Flex: 1, Priority: 3},
		colSource:   {Title: "SOURCE", Min: 8, Priority: 2},
		colStages:   {Title: "STAGES", Min: stagesMin, Priority: 7},
		colDuration: {Title: "DURATION", Min: 8, Priority: 6},
		colCreated:  {Title: "CREATED", Min: 7, Priority: 5},
	}
}

// LoadedMsg carries a fresh page of pipelines for one subscription key.
type LoadedMsg struct {
	Key   poller.Key
	Items []model.Pipeline
	Next  string // cursor of the next page, "" when there is none
}

// nextPageMsg carries one older page loaded on demand (never polled).
type nextPageMsg struct {
	Scope string
	Key   poller.Key
	After string
	Items []model.Pipeline
	Next  string
	Err   error
}

// Module is the palette entry for the pipelines view.
func Module() ui.Module {
	return ui.Module{
		Name: "pipelines", Alias: "pl", Description: "Pipeline list", NeedsProject: true,
		New: func(d ui.Deps) ui.View { return newView(d, time.Now) },
	}
}

// View is the pipeline list screen.
type View struct {
	deps        ui.Deps
	now         func() time.Time
	refFilter   string           // server-side ref filter; empty for now
	items       []model.Pipeline // head + older, merged by ID
	head        []model.Pipeline // latest first page from the poller
	older       []model.Pipeline // pages loaded on demand
	next        string           // cursor for the next older page
	loadingMore bool
	jobs        []poller.Job
	jobKey      poller.Key
	scopeSeen   string
	loaded      bool
	cur         listview.Cursor
	frame       int
	search      listview.Search
	err         error
	width       int // body size from ui.ResizeMsg
	height      int
	pending     modal.Pending
}

func newView(d ui.Deps, now func() time.Time) *View {
	return &View{deps: d, now: now}
}

var (
	_ ui.View          = (*View)(nil)
	_ ui.InputCapturer = (*View)(nil)
	_ ui.Summarizer    = (*View)(nil)
)

// Summary implements ui.Summarizer for the shell's crumb line.
func (v *View) Summary(width int) string {
	if width <= 0 || (!v.loaded && len(v.items) == 0) {
		return ""
	}
	var running, failed, canceled int
	for _, p := range v.items {
		switch p.Status {
		case model.StatusRunning:
			running++
		case model.StatusFailed:
			failed++
		case model.StatusCanceled:
			canceled++
		}
	}
	countPart := func(icon string, n int, st model.Status) string {
		s := fmt.Sprintf("%s %d", icon, n)
		if n == 0 {
			return theme.Dim.Render(s)
		}
		return theme.StatusStyle(st).Render(s)
	}
	out := fmt.Sprintf("%s   %s  %s  %s",
		theme.Dim.Render(fmt.Sprintf("%d pipelines", len(v.items))),
		countPart("◐", running, model.StatusRunning),
		countPart("✕", failed, model.StatusFailed),
		countPart("⊘", canceled, model.StatusCanceled),
	)
	return ansi.Truncate(out, width, "")
}

// pageRows is the number of table rows the last ResizeMsg leaves for the list.
func (v *View) pageRows() int {
	if v.height >= chromeLines+1 {
		return v.height - chromeLines
	}
	return max(v.height-3, 0)
}

// pageSize rounds the visible rows up to a multiple of 10 (so resizing does not
// restart the poller on every row), clamped to [minPage, maxPage].
func (v *View) pageSize() int {
	r := (v.pageRows() + 9) / 10 * 10
	return min(max(r, minPage), maxPage)
}

// scope identifies the data set: project and ref, independent of page size.
func (v *View) scope() string { return v.deps.Project + ":" + v.refFilter }

func (v *View) key() poller.Key {
	return poller.Key(fmt.Sprintf("pipelines:%s:%d", v.scope(), v.pageSize()))
}

// syncScope drops loaded data when the project or ref changed (size-only changes keep it).
func (v *View) syncScope() {
	sc := v.scope()
	if v.scopeSeen != "" && v.scopeSeen != sc {
		v.head, v.older, v.items, v.next = nil, nil, nil, ""
		v.loaded, v.loadingMore, v.cur.Sel, v.err = false, false, 0, nil
	}
	v.scopeSeen = sc
}

// merge rebuilds items from the head and the older pages, dropping duplicates by ID.
func (v *View) merge() {
	seen := make(map[int]bool, len(v.head)+len(v.older))
	out := make([]model.Pipeline, 0, len(v.head)+len(v.older))
	for _, list := range [][]model.Pipeline{v.head, v.older} {
		for _, p := range list {
			if !seen[p.ID] {
				seen[p.ID] = true
				out = append(out, p)
			}
		}
	}
	v.items = out
}

// loadNext fires the one-off next-page request when the cursor sits on the last loaded row.
func (v *View) loadNext() tea.Cmd {
	if v.next == "" || v.loadingMore || v.cur.Sel < len(v.visible())-1 {
		return nil
	}
	v.loadingMore = true
	scope, key, after, ref, size, project, client := v.scope(), v.key(), v.next, v.refFilter, v.pageSize(), v.deps.Project, v.deps.Client
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		page, err := client.ListPipelines(ctx, project, gitlab.ListPipelinesOptions{Ref: ref, First: size, After: after})
		return nextPageMsg{Scope: scope, Key: key, After: after, Items: page.Items, Next: page.Next, Err: err}
	}
}

// Init has nothing to do: the poller fetches immediately.
func (v *View) Init() tea.Cmd { return nil }

// Title is the crumb label.
func (v *View) Title() string { return "pipelines" }

// CapturingInput reports whether the search box or confirm modal has focus.
func (v *View) CapturingInput() bool { return v.search.Active() || v.pending.Active() }

// Hints lists the keys for the hints bar.
func (v *View) Hints() []ui.Hint {
	if v.pending.Active() {
		return ui.ConfirmHints()
	}
	if v.search.Active() {
		return []ui.Hint{{Key: "enter", Label: "apply"}, {Key: "esc", Label: "clear"}}
	}
	ro := !v.deps.CanWrite
	return []ui.Hint{
		{Key: "j/k", Label: "move"},
		{Key: "g/G", Label: "top/bottom"},
		{Key: "/", Label: "search"},
		{Key: "enter", Label: "graph"},
		{Key: "r", Label: "retry", Disabled: ro},
		{Key: "c", Label: "cancel", Disabled: ro},
		{Key: "n", Label: "new", Disabled: ro},
	}
}

// Subscriptions returns the single polling job.
func (v *View) Subscriptions() []poller.Job {
	key, ref, size := v.key(), v.refFilter, v.pageSize()
	if v.jobs != nil && v.jobKey == key {
		return v.jobs
	}
	v.jobKey = key
	v.jobs = []poller.Job{{
		Key:      key,
		Interval: v.deps.Context.Poll(),
		Fetch: func(ctx context.Context) (tea.Msg, bool, error) {
			page, err := v.deps.Client.ListPipelines(ctx, v.deps.Project, gitlab.ListPipelinesOptions{Ref: ref, First: size})
			if err != nil {
				return nil, false, err
			}
			return LoadedMsg{Key: key, Items: page.Items, Next: page.Next}, false, nil
		},
	}}
	return v.jobs
}

func (v *View) visible() []model.Pipeline {
	if v.search.Query() == "" {
		return v.items
	}
	q := strings.ToLower(v.search.Query())
	var out []model.Pipeline
	for _, p := range v.items {
		if strings.Contains(strings.ToLower(p.Ref), q) {
			out = append(out, p)
		}
	}
	return out
}

// Update handles poller results, spinner ticks and keys.
func (v *View) Update(msg tea.Msg) (ui.View, tea.Cmd) {
	v.syncScope()
	switch m := msg.(type) {
	case LoadedMsg:
		return v, v.onLoaded(m)
	case nextPageMsg:
		v.onNextPage(m)
	case poller.ErrMsg:
		if m.Key == v.key() {
			v.err = m.Err
		}
	case ui.ResizeMsg:
		v.width, v.height = m.Width, m.Height
	case ui.TickMsg:
		v.frame = m.Frame
	case tea.KeyMsg:
		switch {
		case v.pending.Active():
			return v, v.pending.Key(m)
		case v.search.Active():
			return v, v.searchKey(m)
		case m.Type == tea.KeyEnter:
			return v, v.openGraph()
		default:
			return v, v.listKey(m)
		}
	}
	return v, nil
}

// onLoaded merges a fresh head page and keeps the selection on the same pipeline.
func (v *View) onLoaded(m LoadedMsg) tea.Cmd {
	if m.Key != v.key() {
		return nil
	}
	prev := v.head
	selID := -1
	if vis := v.visible(); v.cur.Sel < len(vis) {
		selID = vis[v.cur.Sel].ID
	}
	v.head, v.loaded, v.err = m.Items, true, nil
	if len(v.older) == 0 {
		v.next = m.Next
	}
	v.merge()
	for i, p := range v.visible() {
		if p.ID == selID {
			v.cur.Sel = i
			break
		}
	}
	v.cur.Clamp(len(v.visible()))
	if iid, ok := ui.NewlyPassed(prev, m.Items); ok {
		return v.deps.PipelinePassed(v.now(), iid)
	}
	return nil
}

// onNextPage appends an older page loaded on demand.
func (v *View) onNextPage(m nextPageMsg) {
	if m.Scope != v.scope() {
		return // foreign project/ref; syncScope already reset loadingMore
	}
	v.loadingMore = false
	if m.Err != nil {
		v.err = m.Err
		return
	}
	v.older = append(v.older, m.Items...)
	v.next = m.Next
	v.merge()
}

func pipelineNum(p model.Pipeline) int {
	if p.IID > 0 {
		return p.IID
	}
	return p.ID
}

func (v *View) startRetry() tea.Cmd {
	if !v.deps.CanWrite {
		return ui.ReadOnlyToast()
	}
	vis := v.visible()
	if v.cur.Sel >= len(vis) {
		return nil
	}
	p := vis[v.cur.Sel]
	num := pipelineNum(p)
	project, client := v.deps.Project, v.deps.Client
	v.pending.Ask(modal.NewConfirm("Retry pipeline", fmt.Sprintf("Retry pipeline #%d (%s)?", num, textsafe.Ident(p.Ref))), func() tea.Cmd {
		return ui.WriteAction(telemetry.ActionRetryPipeline, fmt.Sprintf("retried pipeline #%d", num), func(ctx context.Context) error {
			_, err := client.RetryPipeline(ctx, project, p.ID)
			return err
		})
	})
	return nil
}

func (v *View) startCancel() tea.Cmd {
	if !v.deps.CanWrite {
		return ui.ReadOnlyToast()
	}
	vis := v.visible()
	if v.cur.Sel >= len(vis) {
		return nil
	}
	p := vis[v.cur.Sel]
	num := pipelineNum(p)
	if p.Status.Terminal() {
		return ui.Toast(fmt.Sprintf("pipeline #%d is not cancelable", num))
	}
	project, client := v.deps.Project, v.deps.Client
	v.pending.Ask(modal.NewConfirm("Cancel pipeline", fmt.Sprintf("Cancel pipeline #%d (%s)?", num, textsafe.Ident(p.Ref))), func() tea.Cmd {
		return ui.WriteAction(telemetry.ActionCancelPipeline, fmt.Sprintf("canceled pipeline #%d", num), func(ctx context.Context) error {
			_, err := client.CancelPipeline(ctx, project, p.ID)
			return err
		})
	})
	return nil
}

// openGraph pushes the graph view of the selected pipeline.
func (v *View) openGraph() tea.Cmd {
	vis := v.visible()
	if v.cur.Sel >= len(vis) {
		return nil
	}
	nv := pipeline.New(v.deps, v.deps.Project, vis[v.cur.Sel].IID)
	return func() tea.Msg { return ui.PushMsg{View: nv} }
}

// openNewPipeline pushes the new-pipeline form, or shows a read-only toast when CanWrite is false.
func (v *View) openNewPipeline() tea.Cmd {
	if !v.deps.CanWrite {
		return ui.ReadOnlyToast()
	}
	defaultRef := ""
	if vis := v.visible(); v.cur.Sel < len(vis) {
		if ref := vis[v.cur.Sel].Ref; !strings.ContainsRune(ref, unicode.ReplacementChar) {
			defaultRef = ref
		}
	}
	nv := newpipeline.New(v.deps, defaultRef)
	return func() tea.Msg { return ui.PushMsg{View: nv} }
}

func (v *View) listKey(m tea.KeyMsg) tea.Cmd {
	key := m.String()
	if !v.cur.Move(key, len(v.visible()), 0) {
		switch key {
		case "/":
			v.search.Start()
		case "r":
			return v.startRetry()
		case "c":
			return v.startCancel()
		case "n":
			return v.openNewPipeline()
		case "esc":
			v.search.Set("")
			v.cur.Clamp(len(v.visible()))
		}
	}
	return v.loadNext()
}

func (v *View) searchKey(m tea.KeyMsg) tea.Cmd {
	switch v.search.Key(m) {
	case listview.Cleared, listview.Edited:
		v.cur.Sel = 0
	case listview.Down:
		return v.listKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")})
	case listview.Up:
		return v.listKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("k")})
	}
	return nil
}

func statusLabel(s model.Status) string {
	switch s {
	case model.StatusSuccess:
		return "passed"
	case model.StatusFailed:
		return "failed"
	case model.StatusRunning:
		return "running"
	case model.StatusManual:
		return "manual"
	case model.StatusPending, model.StatusWaitingForResource, model.StatusPreparing, model.StatusScheduled:
		return "pending"
	case model.StatusSkipped:
		return "skipped"
	case model.StatusCanceled:
		return "canceled"
	case model.StatusCreated:
		return "created"
	}
	return string(s)
}

func fmtDuration(d time.Duration) string {
	if d <= 0 {
		return "-"
	}
	s := int(d.Seconds())
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

func (v *View) ago(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	d := v.now().Sub(t)
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

// agoText is the detail-line form: "4m ago", but plain "now" and "-".
func (v *View) agoText(t time.Time) string {
	a := v.ago(t)
	if a == "now" || a == "-" {
		return a
	}
	return a + " ago"
}

func (v *View) row(p model.Pipeline, selected bool, l table.Layout) string {
	bg, marker := listview.RowStyle(selected)
	plain := bg(lipgloss.NewStyle())
	cells := []string{
		colStatus:   bg(theme.StatusStyle(p.Status)).Render(theme.StatusIcon(p.Status, v.frame) + " " + statusLabel(p.Status)),
		colID:       bg(lipgloss.NewStyle().Bold(true)).Render(fmt.Sprintf("#%d", p.ID)),
		colRef:      bg(lipgloss.NewStyle().Foreground(theme.ColorAccent2)).Render(refLabel(p.Ref)),
		colTitle:    plain.Render(p.Title),
		colSHA:      bg(theme.Dim).Render(p.SHA),
		colAuthor:   plain.Render(p.Author),
		colSource:   bg(theme.Dim).Render(sourceLabel(p.Source)),
		colStages:   stages.Render(p.Stages, l.Widths[colStages], v.frame, bg),
		colDuration: plain.Render(fmtDuration(p.Duration)),
		colCreated:  bg(theme.Dim).Render(v.ago(p.CreatedAt)),
	}
	return bg(theme.Accent).Render(marker) + l.RowStyled(cells, colGap, plain)
}

func (v *View) filterLine(width int) string {
	if v.search.Active() {
		return v.search.Line(width)
	}
	ref := "all"
	if q := v.search.Query(); q != "" {
		ref = q
	} else if v.refFilter != "" {
		ref = v.refFilter
	}
	chips := []string{
		chip.Render("ref", ref, ref != "all"),
		chip.Render("status", "all", false),
		chip.Render("source", "all", false),
		chip.Render("author", "all", false),
	}
	left := strings.Join(chips, "  ")
	right := chip.Legend([2]string{"/", "search"})
	gap := width - ansi.StringWidth(left) - ansi.StringWidth(right)
	if gap < 1 {
		return ansi.Truncate(left, width, "")
	}
	return left + strings.Repeat(" ", gap) + right
}

// View renders the list, the count line and the detail box.
func (v *View) View(width, height int) string {
	vis := v.visible()
	showBox := height >= chromeLines+1 && width >= minDetailW
	rows := max(height-3, 0)
	if showBox {
		rows = height - chromeLines
	}
	cols := columns(v.items)
	layout := table.Compute(cols, max(width-listview.MarkerWidth, 0), colGap)
	lines := []string{v.filterLine(width), listview.Header(layout, cols, width)}
	lines = append(lines, listview.Body(listview.Spec{
		Loaded: v.loaded, Err: v.err, ErrText: ui.ErrText, What: "pipelines",
		Empty: "no pipelines yet for " + v.deps.Project, NoMatch: "no pipelines match " + v.search.Query(),
		Total: len(v.items), Rows: rows, Sel: v.cur.Sel, N: len(vis),
		Row: func(i int, sel bool) string { return v.row(vis[i], sel, layout) },
	}, width)...)
	count := fmt.Sprintf("%d of %d pipelines", len(vis), len(v.items))
	if v.loadingMore {
		count += "   loading…"
	}
	lines = append(lines, theme.Dim.Render(ansi.Truncate(count, width, "…")))
	if showBox {
		lines = append(lines, v.detail(vis, width)...)
	}
	if len(lines) > height {
		lines = lines[:max(height, 0)]
	}
	out := strings.Join(lines, "\n")
	return ui.Overlay(out, v.pending.View(width), width, height)
}

func (v *View) detail(vis []model.Pipeline, width int) []string {
	inner := max(width-4, 1)
	title, commit, info := "", "", ""
	if v.cur.Sel < len(vis) {
		p := vis[v.cur.Sel]
		title = fmt.Sprintf("#%d", p.ID)
		commit = lipgloss.NewStyle().Bold(true).Render(ansi.Truncate(p.Title, inner, "…"))
		info = ansi.Truncate(fmt.Sprintf("author %s   commit %s   ref %s   source %s   created %s",
			p.Author, p.SHA, refLabel(p.Ref), sourceLabel(p.Source), v.agoText(p.CreatedAt)), inner, "…")
		info = theme.Dim.Render(info)
	}
	actionHint := theme.Dim.Render("r") + " retry   " + theme.Dim.Render("c") + " cancel"
	if !v.deps.CanWrite {
		actionHint = theme.Dim.Render("r retry   c cancel")
	}
	last := theme.Dim.Render("enter") + " graph   " + actionHint
	if v.err != nil {
		last = theme.Warn.Render(ansi.Truncate("⚠ "+ui.ErrText(v.err), inner, "…"))
	}
	top := "┌─ " + title + " "
	top += strings.Repeat("─", max(width-ansi.StringWidth(top)-1, 0)) + "┐"
	top = ansi.Truncate(top, width, "")
	box := func(s string) string {
		return theme.Border.Render("│ ") + textfmt.Fit(s, inner) + theme.Border.Render(" │")
	}
	return []string{
		theme.Border.Render(top),
		box(commit), box(info), box(last),
		theme.Border.Render("└" + strings.Repeat("─", max(width-2, 0)) + "┘"),
	}
}

// refLabel renders merge-request refs (refs/merge-requests/<iid>/head|merge|train) as !<iid>.
func refLabel(ref string) string {
	rest, ok := strings.CutPrefix(ref, "refs/merge-requests/")
	if !ok {
		return ref
	}
	iid, _, _ := strings.Cut(rest, "/")
	if iid == "" {
		return ref
	}
	return "!" + iid
}

// sourceLabel shortens long pipeline source names.
func sourceLabel(s string) string {
	switch s {
	case "merge_request_event":
		return "mr"
	case "parent_pipeline":
		return "parent"
	case "external_pull_request_event":
		return "pr"
	case "ondemand_dast_scan", "ondemand_dast_validation":
		return "dast"
	}
	return s
}

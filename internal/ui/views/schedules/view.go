// Package schedules is the :schedules module: pipeline schedules with run now and an active on/off toggle.
package schedules

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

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
	"gitlab.com/yagizkambak/glabby/internal/ui/views/pipeline"
)

const (
	pollInterval = 30 * time.Second
	colGap       = 1
	// chromeLines: filter line, header, count line and the 6-line detail box.
	chromeLines = 9
	minDetailW  = 5 // narrower than this the detail box is skipped
	inactiveMsg = "— inactive"
)

// Column indexes into columns().
const (
	colActive = iota
	colDesc
	colCron
	colWhen
	colRef
	colNext
	colLast
	colOwner
)

// columns returns the table columns. On narrow widths OWNER goes first, then
// WHEN, REF and LAST PIPELINE; the description, the dot and the countdown stay longest.
func columns() []table.Column {
	return []table.Column{
		colActive: {Title: "", Min: 3, Priority: 10},
		colDesc:   {Title: "DESCRIPTION", Min: 21, Flex: 2, Priority: 9},
		colCron:   {Title: "CRON", Min: 14, Priority: 7},
		colWhen:   {Title: "WHEN", Min: 24, Flex: 1, Priority: 4},
		colRef:    {Title: "REF", Min: 6, Priority: 5},
		colNext:   {Title: "NEXT RUN", Min: 14, Priority: 8},
		colLast:   {Title: "LAST PIPELINE", Min: 21, Priority: 6},
		colOwner:  {Title: "OWNER", Min: 6, Flex: 1, Priority: 3},
	}
}

// loadedMsg carries the schedules for one subscription key.
type loadedMsg struct {
	Key   poller.Key
	Items []model.Schedule
}

// Module is the palette entry for the schedules view.
func Module() ui.Module {
	return ui.Module{
		Name: "schedules", Alias: "sch", Description: "Pipeline schedules", NeedsProject: true,
		New: func(d ui.Deps) ui.View { return newView(d, time.Now) },
	}
}

// View is the schedules screen.
type View struct {
	deps       ui.Deps
	now        func() time.Time
	items      []model.Schedule
	loaded     bool
	err        error
	cur        listview.Cursor
	frame      int
	search     listview.Search
	jobs       []poller.Job
	jobProject string
	pending    modal.Pending
}

func newView(d ui.Deps, now func() time.Time) *View {
	return &View{deps: d, now: now}
}

var (
	_ ui.View          = (*View)(nil)
	_ ui.InputCapturer = (*View)(nil)
	_ ui.Summarizer    = (*View)(nil)
)

func (v *View) key() poller.Key { return poller.Key("schedules:" + v.deps.Project) }

// Init has nothing to do: the poller fetches immediately.
func (v *View) Init() tea.Cmd { return nil }

// Title is the crumb label.
func (v *View) Title() string { return "schedules" }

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
	ro := !v.deps.CanWrite
	return []ui.Hint{
		{Key: "j/k", Label: "move"},
		{Key: "/", Label: "search"},
		{Key: "enter", Label: "last pipeline"},
		{Key: "R", Label: "run now", Disabled: ro},
		{Key: "space", Label: "on/off", Disabled: ro},
	}
}

// Subscriptions returns the single polling job (rebuilt when the project changes).
func (v *View) Subscriptions() []poller.Job {
	if v.jobs != nil && v.jobProject == v.deps.Project {
		return v.jobs
	}
	v.jobProject = v.deps.Project
	key, project, client := v.key(), v.deps.Project, v.deps.Client
	v.jobs = []poller.Job{{
		Key:      key,
		Interval: ui.PollInterval(v.deps.Context, pollInterval),
		Fetch: func(ctx context.Context) (tea.Msg, bool, error) {
			items, err := client.ListSchedules(ctx, project)
			if err != nil {
				return nil, false, err
			}
			return loadedMsg{Key: key, Items: items}, false, nil
		},
	}}
	return v.jobs
}

// Summary implements ui.Summarizer for the shell's crumb line.
func (v *View) Summary(width int) string {
	if width <= 0 || !v.loaded {
		return ""
	}
	var active, inactive int
	for _, s := range v.items {
		if s.Active {
			active++
		} else {
			inactive++
		}
	}
	out := fmt.Sprintf("%s   %s  %s",
		theme.Dim.Render(fmt.Sprintf("%d schedules", len(v.items))),
		theme.OK.Render(fmt.Sprintf("● %d active", active)),
		theme.Dim.Render(fmt.Sprintf("○ %d inactive", inactive)),
	)
	return ansi.Truncate(out, width, "")
}

func (v *View) visible() []model.Schedule {
	query := v.search.Query()
	if query == "" {
		return v.items
	}
	q := strings.ToLower(query)
	var out []model.Schedule
	for _, s := range v.items {
		if strings.Contains(strings.ToLower(s.Description+" "+s.Ref+" "+s.Owner+" "+s.Cron), q) {
			out = append(out, s)
		}
	}
	return out
}

func (v *View) clamp() {
	v.cur.Clamp(len(v.visible()))
}

// Update handles poller results, ticks and keys.
func (v *View) Update(msg tea.Msg) (ui.View, tea.Cmd) {
	switch m := msg.(type) {
	case loadedMsg:
		v.onLoaded(m)
	case poller.ErrMsg:
		if m.Key == v.key() {
			v.err = m.Err
		}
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
	case m.Type == tea.KeyEnter:
		return v.openLastPipeline()
	}
	return v.listKey(m)
}

// onLoaded stores a poll result and keeps the selection on the same schedule.
func (v *View) onLoaded(m loadedMsg) {
	if m.Key != v.key() {
		return
	}
	selID := -1
	if s, ok := v.selected(); ok {
		selID = s.ID
	}
	v.items, v.loaded, v.err = m.Items, true, nil
	for i, s := range v.visible() {
		if s.ID == selID {
			v.cur.Sel = i
			break
		}
	}
	v.clamp()
}

// selected returns the schedule under the cursor.
func (v *View) selected() (model.Schedule, bool) {
	vis := v.visible()
	if v.cur.Sel >= len(vis) {
		return model.Schedule{}, false
	}
	return vis[v.cur.Sel], true
}

// startAction asks for confirmation, then runs call and reports the outcome.
func (v *View) startAction(title, body, done string, call func(ctx context.Context) error) tea.Cmd {
	v.pending.Ask(modal.NewConfirm(title, body), func() tea.Cmd {
		return ui.WriteAction(telemetry.ActionScheduleAction, done, call)
	})
	return nil
}

func (v *View) startRunNow() tea.Cmd {
	if !v.deps.CanWrite {
		return ui.ReadOnlyToast()
	}
	s, ok := v.selected()
	if !ok {
		return nil
	}
	project, client := v.deps.Project, v.deps.Client
	return v.startAction("Run schedule now",
		fmt.Sprintf("Start a pipeline for %q on %s now?", s.Description, s.Ref),
		fmt.Sprintf("started schedule %q", s.Description),
		func(ctx context.Context) error { return client.PlaySchedule(ctx, project, s.ID) })
}

func (v *View) startToggle() tea.Cmd {
	if !v.deps.CanWrite {
		return ui.ReadOnlyToast()
	}
	s, ok := v.selected()
	if !ok {
		return nil
	}
	project, client := v.deps.Project, v.deps.Client
	target := !s.Active
	verb, past := "Turn off", "turned off"
	if target {
		verb, past = "Turn on", "turned on"
	}
	return v.startAction(verb+" schedule",
		fmt.Sprintf("%s schedule %q?", verb, s.Description),
		fmt.Sprintf("%s schedule %q", past, s.Description),
		func(ctx context.Context) error { return client.SetScheduleActive(ctx, project, s.ID, target) })
}

// openLastPipeline pushes the graph of the selected schedule's last pipeline.
func (v *View) openLastPipeline() tea.Cmd {
	s, ok := v.selected()
	if !ok {
		return nil
	}
	if s.Last == nil || s.Last.IID == 0 {
		return ui.Toast("schedule has no pipeline yet")
	}
	nv := pipeline.New(v.deps, v.deps.Project, s.Last.IID)
	return func() tea.Msg { return ui.PushMsg{View: nv} }
}

func (v *View) listKey(m tea.KeyMsg) tea.Cmd {
	if v.cur.Move(m.String(), len(v.visible()), 0) {
		return nil
	}
	switch m.String() {
	case "/":
		v.search.Start()
	case "R":
		return v.startRunNow()
	case " ":
		return v.startToggle()
	case "esc":
		v.search.Set("")
		v.clamp()
	}
	return nil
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
	return nil
}

// countdown renders the time until next as "in 15h 11m", "in 4m 12s" or "in 2d 3h";
// a time that has passed reads "starting…" (the schedule is about to fire).
func countdown(next, now time.Time) string {
	if next.IsZero() {
		return "—"
	}
	if passed(next, now) {
		return "starting…"
	}
	d := next.Sub(now).Truncate(time.Second)
	switch {
	case d >= 24*time.Hour:
		return fmt.Sprintf("in %dd %dh", int(d.Hours())/24, int(d.Hours())%24)
	case d >= time.Hour:
		return fmt.Sprintf("in %dh %dm", int(d.Hours()), int(d.Minutes())%60)
	}
	return fmt.Sprintf("in %dm %ds", int(d.Minutes()), int(d.Seconds())%60)
}

// passed reports whether next is due: less than a second away counts, so the
// countdown never shows "in 0m 0s".
func passed(next, now time.Time) bool { return next.Sub(now) < time.Second }

func pipelineNum(p model.Pipeline) int {
	if p.IID > 0 {
		return p.IID
	}
	return p.ID
}

func (v *View) row(s model.Schedule, selected bool, l table.Layout) string {
	// Inactive rows are Dim throughout; selection only adds the background.
	style := func(base lipgloss.Style) lipgloss.Style {
		if !s.Active {
			base = theme.Dim
		}
		if selected {
			return base.Background(theme.ColorSelected)
		}
		return base
	}
	plain := style(lipgloss.NewStyle())
	fill := lipgloss.NewStyle()
	if selected {
		fill = fill.Background(theme.ColorSelected)
	}

	dot, dotStyle := "○", style(theme.Dim)
	if s.Active {
		dot, dotStyle = "●", style(theme.OK)
	}
	next := style(lipgloss.NewStyle()).Render(countdown(s.NextRunAt, v.now()))
	if !s.Active {
		next = plain.Render(inactiveMsg)
	} else if !s.NextRunAt.IsZero() && passed(s.NextRunAt, v.now()) {
		next = style(lipgloss.NewStyle().Foreground(theme.ColorRunning)).Render("starting…")
	}
	last := plain.Render("—")
	if s.Last != nil {
		st := s.Last.Status
		icon := style(theme.StatusStyle(st)).Render(theme.StatusIcon(st, v.frame))
		last = icon + plain.Render(fmt.Sprintf(" #%d %s", pipelineNum(*s.Last), textfmt.Ago(v.now(), s.Last.CreatedAt, "", false)))
	}
	cells := []string{
		colActive: dotStyle.Render(" " + dot + " "),
		colDesc:   plain.Render(s.Description),
		colCron:   style(theme.Accent2).Render(s.Cron),
		colWhen:   style(theme.Dim).Render(humanCron(s.Cron, s.CronTZ)),
		colRef:    plain.Render(s.Ref),
		colNext:   next,
		colLast:   last,
		colOwner:  plain.Render(s.Owner),
	}
	return listview.Marker(selected) + l.RowStyled(cells, colGap, fill)
}

func (v *View) filterLine(width int) string {
	if v.search.Active() {
		return v.search.Line(width)
	}
	chips := []string{
		chip.Render("state", "all", false),
		chip.Render("owner", "any", false),
	}
	if q := v.search.Query(); q != "" {
		chips = append(chips, chip.Render("search", q, true))
	}
	left := strings.Join(chips, "  ")
	right := chip.Legend([2]string{"/", "search"})
	return textfmt.JoinLR(left, right, width)
}

// View renders the list, the count line and the detail box.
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
	body := listview.Body(listview.Spec{
		Loaded: v.loaded, Err: v.err, ErrText: ui.ErrText, What: "schedules",
		Empty:   "no schedules in " + v.deps.Project,
		NoMatch: "no schedules match " + v.search.Query(),
		Total:   len(v.items), Rows: rows, Sel: v.cur.Sel, N: len(vis),
		Row: func(i int, sel bool) string { return v.row(vis[i], sel, layout) },
	}, width)
	lines = append(lines, body...)
	lines = append(lines, theme.Dim.Render(ansi.Truncate(fmt.Sprintf("%d of %d schedules", len(vis), len(v.items)), width, "…")))
	if showBox {
		lines = append(lines, v.detail(vis, width)...)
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

// historyIcons renders the last five pipeline statuses, falling back to the last pipeline alone.
func (v *View) historyIcons(s model.Schedule) string {
	hist := s.History
	if len(hist) == 0 && s.Last != nil {
		hist = []model.Status{s.Last.Status}
	}
	if len(hist) == 0 {
		return theme.Dim.Render("none")
	}
	if len(hist) > 5 {
		hist = hist[len(hist)-5:]
	}
	parts := make([]string, len(hist))
	for i, st := range hist {
		parts[i] = theme.StatusStyle(st).Render(theme.StatusIcon(st, v.frame))
	}
	return strings.Join(parts, " ")
}

// detail renders the 6-line box; the title is the description and "R run now" sits in the top-right border.
func (v *View) detail(vis []model.Schedule, width int) []string {
	inner := max(width-4, 1)
	title := ""
	var l1, l2, l3, l4 string
	if v.cur.Sel < len(vis) {
		s := vis[v.cur.Sel]
		title = s.Description
		l1 = fmt.Sprintf("runs %s (%s)   next %s", humanCron(s.Cron, s.CronTZ), s.Cron, nextText(s, v.now()))
		keys := "none"
		if len(s.VariableKeys) > 0 {
			keys = strings.Join(s.VariableKeys, ", ")
		}
		l2 = "variables " + keys + "   values hidden"
		last := "last "
		if len(s.History) > 0 {
			last = "last 5 "
		}
		l3 = last + v.historyIcons(s) + theme.Dim.Render("   enter opens the last pipeline")
		l4 = "owner " + s.Owner
		if !s.Active {
			l4 += "   " + theme.Warn.Render("inactive: space turns it back on")
		}
		l1, l2 = theme.Dim.Render(ansi.Truncate(l1, inner, "…")), theme.Dim.Render(ansi.Truncate(l2, inner, "…"))
	}
	if v.err != nil {
		l4 = theme.Warn.Render(ansi.Truncate("⚠ "+ui.ErrText(v.err), inner, "…"))
	}
	right := " R run now "
	left := "┌─ " + ansi.Truncate(title, max(width-ansi.StringWidth(right)-6, 0), "…") + " "
	fill := max(width-ansi.StringWidth(left)-ansi.StringWidth(right)-2, 0)
	top := theme.Border.Render(left+strings.Repeat("─", fill)) + theme.Dim.Render(right) + theme.Border.Render("─┐")
	if ansi.StringWidth(left)+ansi.StringWidth(right)+2 > width {
		top = theme.Border.Render(ansi.Truncate("┌─ "+title+" "+strings.Repeat("─", width), width-1, "") + "┐")
	}
	box := func(s string) string {
		return theme.Border.Render("│ ") + textfmt.Fit(s, inner) + theme.Border.Render(" │")
	}
	return []string{
		top, box(l1), box(l2), box(l3), box(l4),
		theme.Border.Render("└" + strings.Repeat("─", max(width-2, 0)) + "┘"),
	}
}

func nextText(s model.Schedule, now time.Time) string {
	if !s.Active {
		return "inactive"
	}
	return countdown(s.NextRunAt, now)
}

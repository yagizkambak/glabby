// Package ratelimitview is the :ratelimit (:rl) module: the API budget, the
// request history and what the poller is doing. It makes no API calls.
package ratelimitview

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/poller"
	"gitlab.com/yagizkambak/glabby/internal/ratelimit"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/listview"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/table"
	"gitlab.com/yagizkambak/glabby/internal/ui/textfmt"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

const (
	gaugeCells     = 46
	chartRows      = 7
	chartMinutes   = 60
	leftBoxWidth   = 66
	rightBoxMax    = 66
	minRightWidth  = 28 // narrower than this the events box is dropped
	dockHeight     = chartRows + 3
	budgetLines    = 2
	minDockHeight  = budgetLines + 1 + dockHeight + 3 // below this the dock gives way to the table
	tableGap       = 1
	gutterWidth    = 2
	minShrinkWidth = 69 // chart box stays at least 40 wide
	resetNote      = "counts reset when the app restarts"
)

// Module is the palette entry for the rate-limit view.
func Module() ui.Module {
	return ui.Module{
		Name: "ratelimit", Alias: "rl", Description: "API budget, request history and polling",
		New: func(d ui.Deps) ui.View {
			v := &View{deps: d, now: time.Now}
			v.refresh()
			return v
		},
	}
}

// View shows the budget gauge, the request chart, throttle events and the
// poller's subscriptions. Everything it shows is read from memory.
type View struct {
	deps          ui.Deps
	now           func() time.Time
	width, height int
	sel           int
	selKey        poller.Key // the selected subscription, followed across refreshes

	stats   ratelimit.Stats
	minutes [chartMinutes]int
	events  []ratelimit.Event
	jobs    []poller.JobInfo
}

var (
	_ ui.View       = (*View)(nil)
	_ ui.Summarizer = (*View)(nil)
)

// Init has nothing to load.
func (v *View) Init() tea.Cmd { return nil }

// Title is the crumb label.
func (v *View) Title() string { return "ratelimit" }

// Hints lists the keys for the hints bar.
func (v *View) Hints() []ui.Hint {
	return []ui.Hint{
		{Key: "j/k", Label: "move"},
		{Key: "enter", Label: "owning view"},
		{Key: "esc", Label: "back"},
	}
}

// Subscriptions is empty: the view reads in-memory state on the shell tick.
func (v *View) Subscriptions() []poller.Job { return nil }

// level is the current poll multiplier, from the stats and not from the latest event.
func (v *View) level() float64 { return ratelimit.MultiplierAt(v.stats, v.now()) }

// Summary is the crumb-line state, for example "poll ×2 slow".
func (v *View) Summary(width int) string {
	lvl := v.level()
	return ansi.Truncate(levelStyle(lvl).Render("poll ×"+levelText(lvl)+" "+levelWord(lvl)), width, "")
}

func (v *View) refresh() {
	if v.deps.Client != nil {
		v.stats = v.deps.Client.RateLimit()
	}
	if v.deps.History != nil {
		v.minutes = v.deps.History.Minutes()
		v.events = v.deps.History.Events()
	}
	if v.deps.PollerSnapshot != nil {
		v.jobs = v.deps.PollerSnapshot()
	}
	for i, j := range v.jobs {
		if j.Key == v.selKey {
			v.sel = i
			return
		}
	}
	v.setSel(v.sel)
}

// setSel clamps i into the list and remembers the key under it.
func (v *View) setSel(i int) {
	v.sel = max(min(i, len(v.jobs)-1), 0)
	v.selKey = ""
	if v.sel < len(v.jobs) {
		v.selKey = v.jobs[v.sel].Key
	}
}

// refreshEvery is the number of shell ticks (100ms each) between refreshes.
const refreshEvery = 10

// Update refreshes on the shell tick and handles the keys.
func (v *View) Update(msg tea.Msg) (ui.View, tea.Cmd) {
	switch m := msg.(type) {
	case ui.ResizeMsg:
		v.width, v.height = m.Width, m.Height
	case ui.TickMsg:
		if m.Frame%refreshEvery == 0 {
			v.refresh()
		}
	case tea.KeyMsg:
		return v, v.key(m)
	}
	return v, nil
}

func (v *View) key(m tea.KeyMsg) tea.Cmd {
	cur := listview.Cursor{Sel: v.sel}
	if cur.Move(m.String(), len(v.jobs), 0) {
		v.setSel(cur.Sel)
		return nil
	}
	switch m.String() {
	case "enter":
		if v.sel >= len(v.jobs) {
			return nil
		}
		k := v.jobs[v.sel].Key
		return func() tea.Msg { return ui.RaiseMsg{Key: k} }
	}
	return nil
}

// keyText is a poller key without the shell's fence, safe to draw: keys hold
// project paths and context names.
func keyText(k poller.Key) string { return textsafe.Ident(string(ui.UnfenceKey(k))) }

// viewName is the part of a poller key before the first colon, once the shell's fence is removed.
func viewName(k poller.Key) string {
	s := keyText(k)
	if i := strings.IndexByte(s, ':'); i > 0 {
		return s[:i]
	}
	return s
}

func levelText(l float64) string {
	if l <= 1 {
		return "1.0"
	}
	return strconv.FormatFloat(l, 'f', -1, 64)
}

func levelWord(l float64) string {
	switch {
	case l <= 1:
		return "normal"
	case l <= 2:
		return "slow"
	case l <= 4:
		return "slower"
	}
	return "slowest"
}

func levelStyle(l float64) lipgloss.Style {
	switch {
	case l <= 1:
		return theme.OK
	case l <= 2:
		return theme.Warn
	}
	return lipgloss.NewStyle().Foreground(theme.ColorFail)
}

func failStyle() lipgloss.Style { return lipgloss.NewStyle().Foreground(theme.ColorFail) }

// gauge renders cells cells, filled in OK and the rest in Dim.
func gauge(remaining, limit, cells int) string {
	filled := 0
	if limit > 0 {
		filled = max(min((remaining*cells+limit/2)/limit, cells), 0)
	}
	return theme.OK.Render(strings.Repeat("▰", filled)) + theme.Dim.Render(strings.Repeat("▱", cells-filled))
}

// budgetLine picks the longest wording that fits width.
func (v *View) budgetLine(width int) string {
	s := v.stats
	if s.Limit > 0 && !s.Observed {
		return theme.Dim.Render("budget — window reset, waiting for the next response")
	}
	if !s.Observed || s.Limit <= 0 {
		return theme.Dim.Render("budget — no rate-limit headers seen yet")
	}
	left := lipgloss.NewStyle().Bold(true).Render(strconv.Itoa(s.Remaining))
	resets := ""
	if !s.Reset.IsZero() {
		resets = fmt.Sprintf("resets in %ds", max(int(s.Reset.Sub(v.now()).Round(time.Second)/time.Second), 0))
	}
	head := theme.Dim.Render("budget") + " " + gauge(s.Remaining, s.Limit, gaugeCells) + " " + left
	limit := theme.Dim.Render(fmt.Sprintf(" / %d left", s.Limit))
	window := theme.Dim.Render(" in this window")
	tail := ""
	if resets != "" {
		tail = "   " + theme.Dim.Render(resets)
	}
	for _, c := range []string{head + limit + window + tail, head + limit + tail, head + limit} {
		if ansi.StringWidth(c) <= width {
			return c
		}
	}
	return ansi.Truncate(head+limit, width, "")
}

// levelLine shows the thresholds with the active level coloured; the 429 note goes first on narrow widths.
func (v *View) levelLine(width int) string {
	lvl := v.level()
	seg := func(on bool, s string) string {
		if on {
			return levelStyle(lvl).Render(s)
		}
		return theme.Dim.Render(s)
	}
	sep := theme.Dim.Render("  ·  ")
	head := levelStyle(lvl).Render("poll ×"+levelText(lvl)+" "+levelWord(lvl)) + theme.Dim.Render("   →  ")
	steps := seg(lvl == 2, "×2 at ≤50% left") + sep + seg(lvl == 4, "×4 at ≤20%") + sep + seg(lvl >= 8, "×8 at ≤5%")
	full := head + steps + sep + theme.Dim.Render("pause on 429 until Retry-After")
	for _, c := range []string{full, head + steps} {
		if ansi.StringWidth(c) <= width {
			return c
		}
	}
	return ansi.Truncate(head+steps, width, "")
}

// chartScale is the y-axis maximum: the largest count rounded up to 10, at least 10.
func chartScale(maxCount int) int {
	return max((maxCount+9)/10*10, 10)
}

const bars = " ▁▂▃▄▅▆▇█"

// chartGrid returns rows (top first) of bar glyphs for counts, scaled to scale.
func chartGrid(counts []int, scale, rows int) [][]rune {
	glyphs := []rune(bars)
	grid := make([][]rune, rows)
	for r := range grid {
		grid[r] = make([]rune, len(counts))
		for c, n := range counts {
			eighths := 0
			if n > 0 {
				eighths = max(n*rows*8/scale, 1)
			}
			cell := max(min(eighths-(rows-1-r)*8, 8), 0)
			grid[r][c] = glyphs[cell]
		}
	}
	return grid
}

// box draws a titled frame exactly width cells wide around lines.
func box(title string, lines []string, width int) []string {
	inner := max(width-2, 0)
	t := ansi.Truncate(" "+title+" ", max(inner-1, 0), "")
	top := theme.Border.Render("╭─") + theme.Dim.Render(t) +
		theme.Border.Render(strings.Repeat("─", max(inner-1-ansi.StringWidth(t), 0))+"╮")
	out := []string{top}
	for _, l := range lines {
		out = append(out, theme.Border.Render("│")+textfmt.Fit(l, inner)+theme.Border.Render("│"))
	}
	return append(out, theme.Border.Render("╰"+strings.Repeat("─", inner)+"╯"))
}

func (v *View) chartBox(width int) []string {
	inner := max(width-2, 0)
	scale := chartScale(maxOf(v.minutes[:]))
	labelW := len(strconv.Itoa(scale)) + 1
	n := max(min(chartMinutes, inner-labelW), 0)
	counts := v.minutes[chartMinutes-n:]
	grid := chartGrid(counts, scale, chartRows)
	lines := make([]string, 0, chartRows+1)
	for r, row := range grid {
		label := ""
		switch r {
		case 0:
			label = strconv.Itoa(scale)
		case chartRows - 1:
			label = "0"
		}
		var b strings.Builder
		b.WriteString(theme.Dim.Render(strings.Repeat(" ", labelW-1-len(label)) + label + " "))
		for c, g := range row {
			style := theme.Info
			if c == n-1 {
				style = theme.Accent
			}
			b.WriteString(style.Render(string(g)))
		}
		lines = append(lines, b.String())
	}
	ago := strconv.Itoa(n) + "m ago"
	gap := max(n-len(ago)-len("now"), 1)
	lines = append(lines, theme.Dim.Render(strings.Repeat(" ", labelW)+ago+strings.Repeat(" ", gap)+"now"))
	return box("requests / minute · last 60 min", lines, width)
}

func maxOf(xs []int) int {
	m := 0
	for _, x := range xs {
		m = max(m, x)
	}
	return m
}

// eventStyle colours an event by kind and, for slow events, by the ×N level.
func eventStyle(e ratelimit.Event) lipgloss.Style {
	switch e.Kind {
	case "429":
		return failStyle().Bold(true)
	case "5xx":
		return failStyle()
	case "normal":
		return theme.OK
	case "slow":
		if strings.HasSuffix(e.Detail, "×2") {
			return theme.Warn
		}
		return failStyle()
	}
	return lipgloss.NewStyle()
}

func (v *View) eventsBox(width int) []string {
	rows := chartRows + 1
	lines := make([]string, 0, rows)
	for _, e := range v.events {
		if len(lines) == rows-1 {
			break
		}
		lines = append(lines, " "+theme.Dim.Render(e.At.Format("15:04:05"))+"  "+
			eventStyle(e).Render(fmt.Sprintf("%-6s", e.Kind)+"  ")+eventStyle(e).Render(textsafe.Text(e.Detail)))
	}
	if len(lines) == 0 {
		lines = append(lines, " "+theme.Dim.Render("no throttle events"))
	}
	for len(lines) < rows-1 {
		lines = append(lines, "")
	}
	lines = append(lines, " "+theme.Dim.Render(resetNote))
	return box("throttle events", lines, width)
}

func (v *View) dock(width int) []string {
	// Between minShrinkWidth and 94 columns the chart gives up width so the events box still fits.
	leftW := min(leftBoxWidth, width)
	if width >= minShrinkWidth && width < leftBoxWidth+1+minRightWidth {
		leftW = width - 1 - minRightWidth
	}
	left := v.chartBox(leftW)
	if rest := width - leftW - 1; rest >= minRightWidth {
		right := v.eventsBox(min(rest, rightBoxMax))
		for i := range left {
			left[i] += " " + right[i]
		}
	}
	return left
}

func columns() []table.Column {
	return []table.Column{
		{Title: "SUBSCRIPTION", Min: 33, Flex: 1, Priority: 10},
		{Title: "VIEW", Min: 11, Priority: 8},
		{Title: "BASE", Min: 7, Priority: 3},
		{Title: "NOW", Min: 7, Priority: 7},
		{Title: "LAST", Min: 9, Priority: 4},
		{Title: "CALLS/MIN", Min: 11, Priority: 6, Align: table.Right},
		{Title: "ERRORS", Min: 8, Priority: 5, Align: table.Right},
		{Title: "STATE", Min: 14, Priority: 9},
	}
}

func dur(d time.Duration) string {
	if d <= 0 {
		return "—"
	}
	if d < time.Minute {
		return strconv.Itoa(int(d.Round(time.Second)/time.Second)) + "s"
	}
	return d.Round(time.Second).String()
}

func (v *View) last(j poller.JobInfo) string {
	if j.LastRun.IsZero() {
		return "—"
	}
	age := max(v.now().Sub(j.LastRun), 0)
	if age >= time.Minute {
		return strconv.Itoa(int(age/time.Minute)) + "m ago"
	}
	return strconv.Itoa(int(age/time.Second)) + "s ago"
}

// jobCells returns the styled cells of one subscription row.
func (v *View) jobCells(j poller.JobInfo, selected bool) []string {
	bg := func(s lipgloss.Style) lipgloss.Style {
		if selected {
			return s.Background(theme.ColorSelected)
		}
		return s
	}
	plain := bg(lipgloss.NewStyle())
	errs := plain.Render(strconv.Itoa(j.Errors))
	if j.Errors > 0 {
		errs = bg(failStyle()).Render(strconv.Itoa(j.Errors))
	}
	state := bg(theme.Dim).Render("○ hidden view")
	if j.Active {
		state = bg(theme.OK).Render("● polling")
	}
	return []string{
		plain.Render(keyText(j.Key)),
		bg(theme.Accent2).Render(viewName(j.Key)),
		plain.Render(dur(j.Base)),
		plain.Render(dur(j.Effective)),
		plain.Render(v.last(j)),
		plain.Render(strconv.Itoa(j.CallsPerMin)),
		errs,
		state,
	}
}

func (v *View) tableLines(width, rows int) []string {
	cols := columns()
	lay := table.Compute(cols, max(width-gutterWidth, 0), tableGap)
	out := []string{strings.Repeat(" ", gutterWidth) + lay.Header(cols, theme.Dim)}
	if rows <= 0 {
		return out
	}
	if len(v.jobs) == 0 {
		return append(out, "  "+theme.Dim.Render("no subscriptions yet; open a view that polls"))
	}
	cur := listview.Cursor{Sel: v.sel}
	off, end := cur.Window(rows, len(v.jobs))
	for i := off; i < end; i++ {
		sel := i == v.sel
		gutter, fill := "  ", lipgloss.NewStyle()
		if sel {
			gutter, fill = theme.Accent.Render("▌")+theme.Selected.Render(" "), theme.Selected
		}
		out = append(out, gutter+lay.RowStyled(v.jobCells(v.jobs[i], sel), tableGap, fill))
	}
	return out
}

// View renders the budget, the dock and the table. When the height is short
// the dock goes first, then table rows; narrow widths drop the events box.
func (v *View) View(width, height int) string {
	if width <= 0 || height <= 0 {
		return ""
	}
	lines := []string{v.budgetLine(width), v.levelLine(width), ""}
	if height >= minDockHeight {
		lines = append(lines, v.dock(width)...)
		lines = append(lines, "")
	}
	lines = append(lines, v.tableLines(width, height-len(lines)-1)...)
	if len(lines) > height {
		lines = lines[:height]
	}
	for i, l := range lines {
		lines[i] = ansi.Truncate(l, width, "")
	}
	return strings.Join(lines, "\n")
}

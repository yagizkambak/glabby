package pipeline

import (
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/listview"
	"gitlab.com/yagizkambak/glabby/internal/ui/textfmt"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

// axisBuf is the label row and the tick row of the time axis.
type axisBuf struct {
	labels  []byte
	cells   []rune
	prevEnd int // end column of the last label written, -1 before the first
}

func newAxisBuf(barW int) *axisBuf {
	a := &axisBuf{labels: make([]byte, barW), cells: make([]rune, barW), prevEnd: -1}
	for i := range a.labels {
		a.labels[i], a.cells[i] = ' ', '─'
	}
	a.cells[0] = '├'
	return a
}

// tick marks the k-th step at time t and writes its label when it fits.
func (a *axisBuf) tick(k int, t, scale time.Duration) {
	barW := len(a.labels)
	col := tickCol(t, scale, barW)
	if k > 0 && col > 0 && col < barW {
		a.cells[col] = '┼'
	}
	lbl := fmtAxisLabel(t)
	start := min(col, max(barW-len(lbl), 0))
	if (k == 0 || start >= a.prevEnd+1) && start+len(lbl) <= barW {
		copy(a.labels[start:], lbl)
		a.prevEnd = start + len(lbl)
	}
}

// row renders the tick row, with the now marker at nowCol while running.
func (a *axisBuf) row(running bool, nowCol int) string {
	barW := len(a.cells)
	if !running || nowCol < 0 || nowCol >= barW {
		return theme.Border.Render(string(a.cells))
	}
	var b strings.Builder
	if nowCol > 0 {
		b.WriteString(theme.Border.Render(string(a.cells[:nowCol])))
	}
	b.WriteString(theme.Accent.Render("▼"))
	if nowCol+1 < barW {
		b.WriteString(theme.Border.Render(string(a.cells[nowCol+1:])))
	}
	return b.String()
}

func renderTimelineAxis(scale, step time.Duration, barW int, running bool, nowCol int) (labelRow, axisRow string) {
	if barW <= 0 {
		return "", ""
	}
	a := newAxisBuf(barW)
	for k := 0; k <= int(scale/step); k++ {
		a.tick(k, time.Duration(k)*step, scale)
	}
	return theme.Dim.Render(string(a.labels)), a.row(running, nowCol)
}

func timelineDurCell(it timelineItem, durW int, selected bool) string {
	if durW <= 0 {
		return ""
	}
	var lbl string
	var st lipgloss.Style
	j := it.job
	switch j.Status {
	case model.StatusRunning:
		lbl = "running"
		if it.elapsed > 0 {
			lbl = textfmt.Short(it.elapsed)
		}
		st = theme.StatusStyle(model.StatusRunning)
	case model.StatusManual:
		lbl = "manual"
		st = theme.StatusStyle(model.StatusManual)
	case model.StatusFailed:
		lbl = "failed"
		st = theme.StatusStyle(model.StatusFailed)
	default:
		lbl = statusLabel(j.Status)
		if j.Duration > 0 {
			lbl = textfmt.Short(j.Duration)
		}
		st = theme.Dim
	}
	if selected {
		st = st.Background(theme.ColorSelected)
	}
	return st.Render(textfmt.FitRightEllipsis(lbl, durW))
}

// barSpan is a bar in columns: queued over [q, r), running over [r, e).
type barSpan struct{ q, r, e int }

// padQueued gives a queued job that maps to a zero-width queue a one-cell
// queue, or pins it to the last column when it starts beyond the bar.
func (s barSpan) padQueued(barW int) barSpan {
	if s.r != s.q {
		return s
	}
	if s.q < barW {
		s.r = s.q + 1
		s.e = max(s.e, s.r)
		return s
	}
	s.q, s.r, s.e = barW-1, barW, barW
	return s
}

// padRun gives a job with a duration but a zero-width run one cell. A running
// job on the now line shifts left instead, so the now marker stays visible.
func (s barSpan) padRun(running bool, nowCol, barW int) barSpan {
	if s.e != s.r {
		return s
	}
	switch {
	case running && s.r == nowCol && s.r > 0:
		s.r--
		s.q = min(s.q, s.r)
	case s.r < barW:
		s.e = s.r + 1
	case s.r > 0:
		s.r, s.e = barW-1, barW
		s.q = min(s.q, s.r)
	}
	return s
}

// ganttCells maps a job to one kind per bar column.
func ganttCells(it timelineItem, scale time.Duration, barW int, running bool, nowCol int) []barCellKind {
	cells := make([]barCellKind, barW)
	fill := func(from, to int, k barCellKind) {
		for i := from; i < to && i < barW; i++ {
			cells[i] = k
		}
	}
	if it.waiting {
		start := tickCol(it.waitStart, scale, barW)
		if barW >= tlWaitWidth {
			start = min(start, barW-tlWaitWidth)
		}
		fill(start, start+tlWaitWidth, barWait)
	} else {
		s := barSpan{tickCol(it.qStart, scale, barW), tickCol(it.runStart, scale, barW), tickCol(it.runEnd, scale, barW)}
		if it.job.QueuedDuration > 0 {
			s = s.padQueued(barW)
		}
		if it.job.Duration > 0 || it.elapsed > 0 {
			s = s.padRun(running, nowCol, barW)
		}
		fill(s.q, s.r, barQueued)
		fill(s.r, s.e, barRun)
	}
	if running && nowCol >= 0 && nowCol < barW && cells[nowCol] == barEmpty {
		cells[nowCol] = barNow
	}
	return cells
}

// barGlyph is the glyph and style of one cell kind.
func barGlyph(k barCellKind, status model.Status, bg func(lipgloss.Style) lipgloss.Style) (string, lipgloss.Style) {
	switch k {
	case barQueued:
		return "░", bg(lipgloss.NewStyle().Foreground(theme.ColorPending))
	case barRun:
		return "█", bg(theme.StatusStyle(status))
	case barWait:
		return "┄", bg(theme.StatusStyle(model.StatusManual))
	case barNow:
		return "┃", bg(theme.Accent.Faint(true))
	}
	return " ", bg(lipgloss.NewStyle())
}

func renderGanttBar(it timelineItem, scale time.Duration, barW int, running bool, nowCol int, selected bool) string {
	if barW <= 0 {
		return ""
	}
	if scale <= 0 {
		scale = minTimelineScale
	}
	cells := ganttCells(it, scale, barW, running, nowCol)
	bg, _ := listview.RowStyle(selected)
	var b strings.Builder
	for i := 0; i < barW; {
		j := i + 1
		for j < barW && cells[j] == cells[i] {
			j++
		}
		glyph, style := barGlyph(cells[i], it.job.Status, bg)
		b.WriteString(style.Render(strings.Repeat(glyph, j-i)))
		i = j
	}
	return b.String()
}

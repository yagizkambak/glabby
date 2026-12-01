package joblog

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
	"gitlab.com/yagizkambak/glabby/internal/trace"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/textfmt"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

const (
	headerRows  = 3 // status line, section strip and separator
	sparkCells  = 8
	liveBlink   = 4 // frames (100 ms each) per LIVE dot phase
	stripSep    = " › "
	stripEllips = "…"
	minRightW   = 24 // below this much room for the strip the right side is dropped
)

func kb(n int64) string { return fmt.Sprintf("%.1f KB", float64(n)/1024) }

// sectionLabel maps GitLab's own section names to the labels of the strip.
func sectionLabel(section string) (string, bool) {
	switch section {
	case "prepare_executor":
		return "prepare", true
	case "get_sources":
		return "sources", true
	case "restore_cache":
		return "restore", true
	case "step_script":
		return "script", true
	case "after_script":
		return "after", true
	case "archive_cache":
		return "save", true
	case "upload_artifacts_on_success", "upload_artifacts_on_failure":
		return "upload", true
	case "cleanup_file_variables":
		return "cleanup", true
	case "prepare_script":
		return "env", true
	case "download_artifacts":
		return "download", true
	}
	return "", false
}

// shortName is the strip label of a section header: the mapped GitLab name, or
// the first word of the section name (or of the header text without a name).
func shortName(l trace.Line) string {
	if n, ok := sectionLabel(l.Section); ok {
		return n
	}
	src := l.Section
	if src == "" {
		src = textsafe.Text(l.Text) // the parser keeps colours and other controls in it
	}
	if f := strings.FieldsFunc(strings.ToLower(src), func(r rune) bool { return r == '_' || r == '-' || r == ' ' || r == ':' }); len(f) > 0 {
		return f[0]
	}
	return "?"
}

// pill is the status chip: OnAccent text on the status colour.
func (v *View) pill() string {
	st := v.state.Status
	bg := theme.StatusStyle(st).GetForeground()
	return lipgloss.NewStyle().Background(bg).Foreground(theme.ColorOnAccent).Bold(true).
		Render(" " + theme.StatusIcon(st, v.frame) + " " + statusLabel(st) + " ")
}

// statusLabel is the pill text; GitLab's "success" reads as "passed" like the pipeline views.
func statusLabel(s model.Status) string {
	if s == model.StatusSuccess {
		return "passed"
	}
	return string(s)
}

// liveTag is the right side of the status line.
func (v *View) liveTag() string {
	terminal := v.haveState && v.state.Status.Terminal()
	switch {
	case !terminal && v.follow:
		dot := theme.OK.Bold(true)
		if (v.frame/liveBlink)%2 == 1 {
			dot = dot.Faint(true)
		}
		return dot.Render("●") + theme.OK.Bold(true).Render(" LIVE")
	case terminal && v.cursor >= v.rows()-1:
		return theme.Dim.Render("■ end of log")
	default:
		return theme.Dim.Render("‖ paused")
	}
}

// statusLine is header line 1. Drop order on narrow widths: runner, stage, duration.
func (v *View) statusLine(width int) string {
	if !v.haveState {
		left := theme.Dim.Render("Job #" + strconv.Itoa(v.jobID) + " " + v.name + "  loading…")
		if v.err != nil {
			left = theme.Warn.Render("could not load job: " + ui.ErrText(v.err))
		}
		return ansi.Truncate(left, width, "…")
	}
	s := v.state
	pair := func(k, val string) string { return "  " + theme.Dim.Render(k) + " " + val }
	dur := "-"
	if s.Duration > 0 {
		dur = textfmt.Short(s.Duration)
	}
	core := v.pill() + " " + lipgloss.NewStyle().Bold(true).Render(v.name) + " " + theme.Dim.Render("#"+strconv.Itoa(v.jobID))
	right := v.liveTag()
	if v.err != nil {
		right = theme.Warn.Render("⚠ "+ansi.Truncate(ui.ErrText(v.err), max(width/2, 10), "…")) + "  " + right
	}
	for _, left := range []string{
		core + pair("stage", textfmt.OrDash(s.Stage)) + pair("runner", textfmt.OrDash(s.Runner)) + pair("duration", dur),
		core + pair("stage", textfmt.OrDash(s.Stage)) + pair("duration", dur),
		core + pair("duration", dur),
		core,
	} {
		if gap := width - ansi.StringWidth(left) - ansi.StringWidth(right); gap >= 1 {
			return left + strings.Repeat(" ", gap) + right
		}
	}
	if room := width - ansi.StringWidth(right) - 1; room >= ansi.StringWidth(v.pill())+2 {
		return ansi.Truncate(core, room, "…") + " " + right
	}
	return ansi.Truncate(core, width, "…")
}

// sparkline renders the last sparkCells fetch sizes as ▁…█, scaled to the largest.
func sparkline(deltas []int64) string {
	const bars = "▁▂▃▄▅▆▇█"
	r := []rune(bars)
	var top int64
	for _, d := range deltas {
		top = max(top, d)
	}
	var b strings.Builder
	b.WriteString(strings.Repeat(" ", max(sparkCells-len(deltas), 0)))
	for _, d := range deltas[max(len(deltas)-sparkCells, 0):] {
		i := 0
		if top > 0 && d > 0 {
			i = max(int(d*int64(len(r)-1)/top), 1)
		}
		b.WriteRune(r[i])
	}
	return b.String()
}

// sectionStrip is header line 2: the top-level sections around the cursor and
// the trace size with the fetch sparkline.
func (v *View) sectionStrip(width int) string {
	right := theme.Dim.Render("trace ") + kb(v.doc.Bytes()) + " " + theme.Info.Render(sparkline(v.deltas)) +
		" " + theme.Dim.Render("+"+kb(lastOr0(v.deltas)))
	avail := width - ansi.StringWidth(right) - 1
	if avail < minRightW {
		right, avail = "", width
	}
	entries, base, total, cur := v.stripWindow(avail)
	left := fitWindow(entries, base, total, cur, avail)
	if right == "" {
		return ansi.Truncate(left, width, "")
	}
	gap := max(width-ansi.StringWidth(left)-ansi.StringWidth(right), 1)
	return left + strings.Repeat(" ", gap) + right
}

func lastOr0(d []int64) int64 {
	if len(d) == 0 {
		return 0
	}
	return d[len(d)-1]
}

// stripWindow renders the top-level sections near the one holding the cursor,
// relative to it. Only a window of at most 2*stripReach(avail)+1 entries is
// built: more cannot fit in avail cells, so the cost does not grow with the
// number of sections. base is the index of entries[0] among total sections and
// cur the index of the section holding the cursor (the nearest earlier one
// when the cursor is outside any section).
func (v *View) stripWindow(avail int) (entries []string, base, total, cur int) {
	if v.rows() == 0 {
		return nil, 0, 0, 0
	}
	lines := v.doc.Lines()
	li := v.lineAt(v.cursor)
	tops := v.idx.tops
	total = len(tops)
	inside := -1
	if p := sort.SearchInts(tops, li+1) - 1; p >= 0 && v.ownerOf(li) >= 0 {
		inside = p
	}
	cur = max(sort.SearchInts(tops, li)-1, 0)
	if inside >= 0 {
		cur = inside
	}
	failed := v.failedSection()
	reach := stripReach(avail)
	base = max(cur-reach, 0)
	for i := base; i < total && i <= cur+reach; i++ {
		h := tops[i]
		name, dur := shortName(lines[h]), ""
		if d := lines[h].Duration; d > 0 {
			dur = textfmt.Short(d)
		}
		switch {
		case i == inside:
			entries = append(entries, v.currentEntry(name, dur))
		case h < li:
			entries = append(entries, doneEntry(name, dur, i == failed))
		default:
			entries = append(entries, theme.Dim.Render("○ "+name))
		}
	}
	return entries, base, total, cur
}

// stripReach is how many entries on each side of the current one can still be
// seen in avail cells: an entry takes at least 3 cells and a separator 3.
func stripReach(avail int) int { return avail/6 + 2 }

// failedSection is the index in the top-level sections of the section a failed
// job broke in: the last step script, else the last section that is not
// cleanup. -1 when the job did not fail.
func (v *View) failedSection() int {
	if !v.haveState || v.state.Status != model.StatusFailed {
		return -1
	}
	if v.idx.lastStep > 0 {
		return v.idx.lastStep - 1
	}
	return v.idx.lastOther - 1
}

// currentEntry is the highlighted strip entry of the section holding the cursor.
func (v *View) currentEntry(name, dur string) string {
	icon := "◐"
	if v.haveState && !v.state.Status.Terminal() {
		icon = theme.StatusIcon(model.StatusRunning, v.frame)
	}
	sel := theme.Selected
	e := sel.Render(" ") + sel.Foreground(theme.ColorAccent).Bold(true).Render(icon+" "+name)
	if dur != "" {
		e += sel.Foreground(theme.ColorDim).Render(" " + dur)
	}
	return e + sel.Render(" ")
}

// doneEntry is the strip entry of a section before the cursor.
func doneEntry(name, dur string, failed bool) string {
	icon := theme.OK.Render("✓")
	if failed {
		icon = lipgloss.NewStyle().Foreground(theme.ColorFail).Render("✕")
	}
	e := icon + " " + theme.Dim.Render(name)
	if dur != "" {
		e += " " + theme.Dim.Render(dur)
	}
	return e
}

// fitStrip joins the entries; when they do not fit it keeps the current one
// centred as far as possible and marks each cut end with an ellipsis.
func fitStrip(entries []string, cur, avail int) string {
	return fitWindow(entries, 0, len(entries), cur, avail)
}

// fitWindow is fitStrip over entries that are the window [base, base+len) of
// total sections, cur being the index among all of them. The window must hold
// every entry that could fit around cur (see stripReach).
func fitWindow(entries []string, base, total, cur, avail int) string {
	if len(entries) == 0 {
		return ""
	}
	if len(entries) == total {
		if s := joinStrip(entries, base, total, 0, total-1); ansi.StringWidth(s) <= avail {
			return s
		}
	}
	lo, hi := cur-base, cur-base
	for grew := true; grew; {
		grew = false
		for _, side := range []int{-1, 1} {
			l, h := lo, hi
			if side < 0 {
				l--
			} else {
				h++
			}
			if l >= 0 && h < len(entries) && ansi.StringWidth(joinStrip(entries, base, total, l, h)) <= avail {
				lo, hi, grew = l, h, true
			}
		}
	}
	return ansi.Truncate(joinStrip(entries, base, total, lo, hi), avail, stripEllips)
}

// joinStrip joins entries lo..hi of a window starting at section base of
// total, marking each cut end with an ellipsis.
func joinStrip(entries []string, base, total, lo, hi int) string {
	sep := theme.Border.Render(stripSep)
	s := strings.Join(entries[lo:hi+1], sep)
	if base+lo > 0 {
		s = theme.Dim.Render(stripEllips) + sep + s
	}
	if base+hi < total-1 {
		s += sep + theme.Dim.Render(stripEllips)
	}
	return s
}

// header renders the three header rows: status line, section strip, separator.
func (v *View) header(width int) []string {
	return []string{v.statusLine(width), v.sectionStrip(width), theme.Border.Render(strings.Repeat("─", width))}
}

// jumpSection moves the cursor to the previous (-1) or next (1) visible section
// header and turns follow off. At either end the cursor stays.
func (v *View) jumpSection(dir int) {
	v.follow = false
	if v.rows() == 0 {
		return
	}
	li := v.lineAt(v.cursor)
	heads := v.idx.heads
	if dir > 0 {
		for p := sort.SearchInts(heads, li+1); p < len(heads); p++ {
			if v.visibleLine(heads[p]) {
				v.cursor = v.rowNear(heads[p])
				return
			}
		}
		return
	}
	for p := sort.SearchInts(heads, li) - 1; p >= 0; p-- {
		if v.visibleLine(heads[p]) {
			v.cursor = v.rowNear(heads[p])
			return
		}
	}
}

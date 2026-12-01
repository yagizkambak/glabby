package pipeline

import (
	"strings"

	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/textfmt"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

// View renders the summary header, graph and bottom dock (timeline/log tail and detail box).
func (v *View) View(width, height int) string {
	if width <= 0 || height <= 0 {
		return ""
	}
	out := strings.Join(fitLines(v.screenLines(width, height), width, height), "\n")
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

// fitLines pads or cuts lines to exactly height rows, each at most width wide.
func fitLines(lines []string, width, height int) []string {
	for len(lines) < height {
		lines = append(lines, "")
	}
	lines = lines[:height]
	for i, l := range lines {
		if ansi.StringWidth(l) > width {
			lines[i] = ansi.Truncate(l, width, "")
		}
	}
	return lines
}

// screenLines is the unpadded content: the summary header, then the graph.
func (v *View) screenLines(width, height int) []string {
	switch {
	case !v.loaded && v.err != nil:
		return []string{theme.Warn.Render(ansi.Truncate("could not load pipeline: "+ui.ErrText(v.err), width, "…"))}
	case !v.loaded:
		return []string{theme.Dim.Render("loading…")}
	}
	header := renderSummaryHeader(v.graph, v.iid, v.needs, width, v.frame)
	if len(v.columns) == 0 {
		return []string{header, theme.Dim.Render("pipeline has no stages yet")}
	}
	return append([]string{header}, v.graphScreen(width, height)...)
}

// graphScreen is the graph below the one-line header: with the dock when the
// terminal is tall enough, with the detail box alone when it is a little
// shorter, and the bare graph otherwise.
func (v *View) graphScreen(width, height int) []string {
	const headerH = 1
	avail := max(height-headerH, 0)
	deps := v.selectedDeps()
	cur, hasCur := v.current()
	switch {
	case height >= minLowerPanelHeight:
		return v.renderGraphAndDock(width, avail, cur, hasCur, deps)
	case height >= detailLines+frameRows+2+headerH:
		graphAvail := max(avail-detailLines, 0)
		g := v.renderGraphOnly(width, graphAvail, cur, hasCur, deps)
		for len(g) < graphAvail {
			g = append(g, "")
		}
		return append(g[:graphAvail], v.renderDetail(width, detailLines)...)
	}
	return v.renderGraphOnly(width, avail, cur, hasCur, deps)
}

func (v *View) maxColumnCells() int {
	m := 1
	for _, c := range v.columns {
		m = max(m, len(c.cells))
	}
	return m
}

func (v *View) renderGraphOnly(width, avail int, cur cell, hasCur bool, deps depRelations) []string {
	legend := renderDepLegend(cur, hasCur, deps, width)
	colH := avail
	showLegend := legend != "" && avail >= frameRows+2+1
	if showLegend {
		colH = avail - 1
	}
	out := v.graphLines(width, colH, deps)
	if showLegend {
		out = append(out, legend)
	}
	return out
}

func (v *View) renderGraphAndDock(width, avail int, cur cell, hasCur bool, deps depRelations) []string {
	sideBySide := width >= dockSideBySideWidth
	minDockH := minTimelineHeight + detailLines
	if sideBySide {
		minDockH = detailLines
	}

	legend := renderDepLegend(cur, hasCur, deps, width)
	legendH := 0
	if legend != "" {
		legendH = 1
	}
	naturalGraphH := frameRows + 2*v.maxColumnCells() + legendH

	spacerH := 1
	maxGraphH := avail - minDockH - spacerH
	if maxGraphH < frameRows+2+legendH {
		spacerH = 0
		maxGraphH = avail - minDockH
	}
	graphH := min(naturalGraphH, max(maxGraphH, frameRows+2))
	colH := max(graphH-legendH, frameRows+2)

	out := v.graphLines(width, colH, deps)
	if legendH > 0 && len(out)+1+minDockH <= avail {
		out = append(out, legend)
	}
	if avail-len(out) > minDockH {
		out = append(out, "")
	}

	dockH := max(avail-len(out), 0)
	if dockH == 0 {
		return out
	}

	if sideBySide {
		leftW := width * dockTimelinePct / 100
		rightW := max(width-leftW-1, 1)
		left := v.renderLowerPanel(leftW, dockH, deps)
		right := v.renderDetail(rightW, dockH)
		out = append(out, joinSideBySide(left, right, leftW, rightW)...)
		return out
	}

	detH := min(detailLines, dockH)
	tlH := dockH - detH
	if tlH >= 3 {
		out = append(out, v.renderLowerPanel(width, tlH, deps)...)
	} else {
		detH = dockH
	}
	out = append(out, v.renderDetail(width, detH)...)
	return out
}

func (v *View) renderLowerPanel(width, height int, deps depRelations) []string {
	if v.tailOpen {
		return v.renderTail(width, height)
	}
	return v.renderTimeline(width, height, deps)
}

func joinSideBySide(left, right []string, leftW, rightW int) []string {
	n := max(len(left), len(right))
	out := make([]string, n)
	for i := range out {
		l, r := "", ""
		if i < len(left) {
			l = left[i]
		}
		if i < len(right) {
			r = right[i]
		}
		out[i] = textfmt.FitEllipsis(l, leftW) + " " + textfmt.FitEllipsis(r, rightW)
	}
	return out
}

func (v *View) graphLines(width, graphH int, deps depRelations) []string {
	cols := len(v.columns)
	w := colWidth(width, cols)
	n, scrolling := visibleCols(width, cols, w)
	rows := max((graphH-frameRows)/2, 1)
	v.hOff = scrollTo(min(v.hOff, max(cols-n, 0)), v.col, n)
	v.vOff = scrollTo(v.vOff, v.row, rows)
	if !scrolling {
		v.hOff = 0
	}
	var rendered [][]string
	for i := v.hOff; i < v.hOff+n && i < cols; i++ {
		sel := -1
		if i == v.col {
			sel = v.row
		}
		rendered = append(rendered, renderColumn(v.columns[i], w, sel, v.vOff, rows, v.frame, deps))
	}
	out := joinColumns(rendered, w)
	if scrolling {
		left, right := " ", " "
		if v.hOff > 0 {
			left = theme.Accent.Render("◂")
		}
		if v.hOff+n < cols {
			right = theme.Accent.Render("▸")
		}
		for i := range out {
			out[i] = left + out[i] + right
		}
	}
	return out
}

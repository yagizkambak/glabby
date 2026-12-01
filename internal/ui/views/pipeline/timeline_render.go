package pipeline

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/listview"
	"gitlab.com/yagizkambak/glabby/internal/ui/textfmt"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

// timelineCols computes column widths within inner cells.
// Narrow drop order: shrink name (15→8), drop stage, drop dep mark, shrink duration.
func timelineCols(inner int) (stageW, nameW, depW, durW, barPrefixW, barW int) {
	stageW = tlStageW
	nameW = tlNameW
	depW = tlDepW
	durW = tlDurW

	calc := func() (int, int) {
		prefix := tlGutterW
		if stageW > 0 {
			prefix += stageW + 1
		}
		if nameW > 0 {
			prefix += nameW + 1
		}
		if depW > 0 {
			prefix += depW + 1
		}
		suffix := 0
		if durW > 0 {
			suffix = 1 + durW
		}
		return prefix, inner - prefix - suffix
	}

	barPrefixW, barW = calc()
	if barW < tlMinBarW {
		need := tlMinBarW - barW
		shrink := min(need, nameW-tlMinNameW)
		nameW -= shrink
		barPrefixW, barW = calc()
	}
	if barW < tlMinBarW {
		stageW = 0
		barPrefixW, barW = calc()
	}
	if barW < tlMinBarW {
		depW = 0
		barPrefixW, barW = calc()
	}
	if barW < 4 {
		durW = max(durW-(4-barW), 0)
		barPrefixW, barW = calc()
	}
	if barW < 0 {
		nameW = max(nameW+barW, 1)
		barPrefixW, barW = calc()
		if barW < 0 {
			barW = 0
		}
	}
	return stageW, nameW, depW, durW, barPrefixW, barW
}

func buildTimelineRows(items []timelineItem) []timelineRow {
	var rows []timelineRow
	prevStage := ""
	for i, it := range items {
		stageLbl := ""
		if i == 0 || it.stage != prevStage {
			if i > 0 {
				rows = append(rows, timelineRow{isSep: true, jobIdx: -1})
			}
			stageLbl = it.stage
			prevStage = it.stage
		}
		rows = append(rows, timelineRow{stageLabel: stageLbl, item: it, jobIdx: i})
	}
	return rows
}

func renderTimelineLegend(inner int) string {
	queued := lipgloss.NewStyle().Foreground(theme.ColorPending).Render("░")
	run := theme.OK.Render("█")
	wait := theme.StatusStyle(model.StatusManual).Render("┄")
	now := theme.Accent.Faint(true).Render("┃")
	dep := theme.Accent2.Render("◀ ▶")
	legend := queued + theme.Dim.Render(" queued  ") +
		run + theme.Dim.Render(" run  ") +
		wait + theme.Dim.Render(" waiting  ") +
		now + theme.Dim.Render(" now  ") +
		dep + theme.Dim.Render(" needs / dependents")
	return textfmt.FitEllipsis(legend, inner)
}

func renderEmptyBarRow(inner, barPrefixW, barW int, running bool, nowCol int) string {
	if !running || barW <= 0 || nowCol < 0 || nowCol >= barW {
		return strings.Repeat(" ", inner)
	}
	pos := barPrefixW + nowCol
	if pos >= inner {
		return strings.Repeat(" ", inner)
	}
	nowStyle := theme.Accent.Faint(true)
	return strings.Repeat(" ", pos) + nowStyle.Render("┃") + strings.Repeat(" ", max(inner-pos-1, 0))
}

// tlGeom is the column geometry of one timeline render.
type tlGeom struct {
	stageW, nameW, depW, durW int
	barPrefixW, barW, inner   int
	scale, step               time.Duration
	running                   bool
	nowCol                    int // bar column of the now line, or -1
}

func newTLGeom(inner int, span, nowOffset time.Duration, running bool) tlGeom {
	g := tlGeom{inner: inner, running: running, nowCol: -1}
	g.stageW, g.nameW, g.depW, g.durW, g.barPrefixW, g.barW = timelineCols(inner)
	g.scale, g.step = timelineScaleAndStep(span, g.barW)
	if running && g.barW > 0 {
		g.nowCol = tickCol(nowOffset, g.scale, g.barW)
	}
	return g
}

// emptyBar is a row without a job: blank, except for the now line.
func (g tlGeom) emptyBar() string {
	return renderEmptyBarRow(g.inner, g.barPrefixW, g.barW, g.running, g.nowCol)
}

// tlLayout says which optional rows fit in a timeline of a given height:
//   - height >= 6: axis labels and line, body rows, legend;
//   - height == 5: axis labels and line, body rows;
//   - height < 5:  body rows only.
type tlLayout struct {
	showAxis, showLegend bool
	bodyRows             int
}

func newTLLayout(height, barW int) tlLayout {
	l := tlLayout{showAxis: height >= 5 && barW > 0, showLegend: height >= 6}
	overhead := 2
	if l.showAxis {
		overhead += 2
	}
	if l.showLegend {
		overhead++
	}
	l.bodyRows = max(height-overhead, 1)
	return l
}

// sameJob matches a timeline row to the selected job: by ID, or by name for
// jobs without one.
func sameJob(sel, j model.Job) bool {
	if sel.ID > 0 {
		return j.ID == sel.ID
	}
	return j.Name == sel.Name
}

// selectedTimelineRow returns the row index and job index of the selected job,
// or -1, -1.
func (v *View) selectedTimelineRow(rows []timelineRow) (rowIdx, jobIdx int) {
	c, ok := v.current()
	if !ok || c.kind != kindJob {
		return -1, -1
	}
	for i, r := range rows {
		if !r.isSep && sameJob(c.job, r.item.job) {
			return i, r.jobIdx
		}
	}
	return -1, -1
}

// timelineTitle adds the visible job range when the rows scroll.
func timelineTitle(span time.Duration, rows []timelineRow, jobs, off, bodyRows int) string {
	title := fmt.Sprintf("timeline · %s", textfmt.Short(span))
	if len(rows) <= bodyRows {
		return title
	}
	firstJob, lastJob := 0, 0
	for _, r := range rows[off:min(off+bodyRows, len(rows))] {
		if r.isSep {
			continue
		}
		if firstJob == 0 {
			firstJob = r.jobIdx + 1
		}
		lastJob = r.jobIdx + 1
	}
	if firstJob == 0 {
		return title
	}
	return title + fmt.Sprintf(" (%d–%d/%d)", firstJob, lastJob, jobs)
}

// emptyTimeline is the box shown when the pipeline has no jobs.
func emptyTimeline(width, height int, rightHint string) []string {
	out := []string{renderBoxTopWithRight(theme.Dim.Render("timeline"), rightHint, width, theme.Border)}
	for i := range height - 2 {
		line := ""
		if i == 0 {
			line = theme.Dim.Render("no jobs")
		}
		out = append(out, boxRow(line, width))
	}
	return append(out, boxBottom(width))
}

// renderTimeline draws the Mini-Gantt timeline box of exact height maxH,
// including time axis, now line, stage groups, dependency marks and legend.
func (v *View) renderTimeline(width, maxH int, deps depRelations) []string {
	if maxH <= 0 || width <= 0 {
		return nil
	}
	if maxH < 3 || width < 4 {
		return blankLines(width, maxH)
	}
	running := pipelineIsRunning(v.graph.Pipeline.Status)
	items, span, nowOffset := buildTimeline(v.graph.Stages, running, v.clock())
	rightHint := theme.Accent.Render("t") + theme.Dim.Render(" log tail")
	if len(items) == 0 {
		return emptyTimeline(width, maxH, rightHint)
	}

	g := newTLGeom(boxInnerWidth(width), span, nowOffset, running)
	lay := newTLLayout(maxH, g.barW)
	rows := buildTimelineRows(items)
	selRow, selJob := v.selectedTimelineRow(rows)
	if selRow >= 0 {
		v.tlOff = scrollTo(v.tlOff, selRow, lay.bodyRows)
	}
	v.tlOff = min(max(v.tlOff, 0), max(len(rows)-lay.bodyRows, 0))

	title := timelineTitle(span, rows, len(items), v.tlOff, lay.bodyRows)
	lines := []string{renderBoxTopWithRight(theme.Dim.Render(title), rightHint, width, theme.Border)}
	if lay.showAxis {
		lines = append(lines, timelineAxisLines(g, width)...)
	}
	lines = append(lines, v.timelineBodyLines(rows, selJob, deps, g, lay.bodyRows, width)...)
	if lay.showLegend {
		lines = append(lines, boxRow(renderTimelineLegend(g.inner), width))
	}
	return append(lines, boxBottom(width))
}

func timelineAxisLines(g tlGeom, width int) []string {
	labelRow, axisRow := renderTimelineAxis(g.scale, g.step, g.barW, g.running, g.nowCol)
	indent := strings.Repeat(" ", g.barPrefixW)
	return []string{boxRow(indent+labelRow, width), boxRow(indent+axisRow, width)}
}

// timelineBodyLines is bodyRows boxed rows starting at the scroll offset;
// separators and the rows past the end show the empty bar.
func (v *View) timelineBodyLines(rows []timelineRow, selJob int, deps depRelations, g tlGeom, bodyRows, width int) []string {
	lines := make([]string, 0, bodyRows)
	for slot := range bodyRows {
		idx := v.tlOff + slot
		if idx >= len(rows) || rows[idx].isSep {
			lines = append(lines, boxRow(g.emptyBar(), width))
			continue
		}
		r := rows[idx]
		lines = append(lines, boxRow(v.renderTimelineJobRow(r, r.jobIdx == selJob, deps, g), width))
	}
	return lines
}

// jobRowStyle carries the selection styling of one timeline row.
type jobRowStyle struct {
	selected bool
	bg       func(lipgloss.Style) lipgloss.Style
	sp       string // the one-cell separator
}

func newJobRowStyle(selected bool) jobRowStyle {
	bg, _ := listview.RowStyle(selected)
	sp := " "
	if selected {
		sp = bg(lipgloss.NewStyle()).Render(" ")
	}
	return jobRowStyle{selected: selected, bg: bg, sp: sp}
}

func (s jobRowStyle) gutter() string {
	if s.selected {
		return s.bg(theme.Accent).Render("▌")
	}
	return " "
}

// name is the status icon and the job name, within w cells.
func (s jobRowStyle) name(j model.Job, w, frame int) string {
	icon := s.bg(theme.StatusStyle(j.Status)).Render(theme.StatusIcon(j.Status, frame))
	budget := max(w-2, 0)
	if budget == 0 {
		return icon + s.sp
	}
	style := s.bg(lipgloss.NewStyle())
	if s.selected {
		style = style.Bold(true)
	}
	return icon + s.sp + style.Render(textfmt.FitEllipsis(j.Name, budget)) + s.sp
}

// depMark is the upstream or downstream mark of a job, or a blank.
func (s jobRowStyle) depMark(name string, deps depRelations) string {
	glyph := " "
	switch {
	case s.selected:
	case deps.upstream[name]:
		glyph = "◀"
	case deps.downstream[name]:
		glyph = "▶"
	}
	if glyph == " " && !s.selected {
		return " "
	}
	style := s.bg(lipgloss.NewStyle())
	if glyph != " " {
		style = s.bg(theme.Accent2)
	}
	return style.Render(glyph)
}

func (v *View) renderTimelineJobRow(r timelineRow, selected bool, deps depRelations, g tlGeom) string {
	it := r.item
	s := newJobRowStyle(selected)
	var b strings.Builder
	b.WriteString(s.gutter())
	if g.stageW > 0 {
		b.WriteString(s.bg(theme.Dim).Render(textfmt.FitEllipsis(r.stageLabel, g.stageW)) + s.sp)
	}
	if g.nameW > 0 {
		b.WriteString(s.name(it.job, g.nameW, v.frame))
	}
	if g.depW > 0 {
		b.WriteString(s.depMark(it.job.Name, deps) + s.sp)
	}
	b.WriteString(renderGanttBar(it, g.scale, g.barW, g.running, g.nowCol, selected))
	if g.durW > 0 {
		b.WriteString(s.sp + timelineDurCell(it, g.durW, selected))
	}
	row := b.String()
	if rem := g.inner - ansi.StringWidth(row); rem > 0 {
		pad := strings.Repeat(" ", rem)
		if selected {
			pad = s.bg(lipgloss.NewStyle()).Render(pad)
		}
		row += pad
	}
	return row
}

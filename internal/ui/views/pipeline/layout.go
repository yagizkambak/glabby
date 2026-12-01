package pipeline

import (
	"fmt"
	"iter"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ui/textfmt"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

const (
	minColW = 19
	maxColW = 32
	gapW    = 4 // " ─▶ "
	// frameRows: top border, header, separator, bottom border.
	frameRows = 4
)

type cellKind int

const (
	kindJob cellKind = iota
	kindUpstream
	kindDownstream
)

// cell is one selectable entry: a job, or a linked pipeline.
type cell struct {
	kind cellKind
	job  model.Job
	ref  model.PipelineRef
}

// column is one bordered column of the graph.
type column struct {
	title  string
	status model.Status
	kind   cellKind // kindJob for stage/layer columns, else a dashed column
	cells  []cell
}

// depRelations holds direct upstream needs and direct downstream dependents of
// the currently selected job.
type depRelations struct {
	upstream   map[string]bool
	downstream map[string]bool
	upList     []string
	downList   []string
}

func computeDeps(g model.PipelineGraph, selectedName string) depRelations {
	if selectedName == "" {
		return depRelations{}
	}
	res := depRelations{
		upstream:   map[string]bool{},
		downstream: map[string]bool{},
	}
	for j := range allJobs(g) {
		if j.Name == selectedName {
			for _, n := range j.Needs {
				if !res.upstream[n] {
					res.upstream[n] = true
					res.upList = append(res.upList, n)
				}
			}
		}
		if slices.Contains(j.Needs, selectedName) && !res.downstream[j.Name] {
			res.downstream[j.Name] = true
			res.downList = append(res.downList, j.Name)
		}
	}
	return res
}

// allJobs yields every job of the graph in stage order.
func allJobs(g model.PipelineGraph) iter.Seq[model.Job] {
	return func(yield func(model.Job) bool) {
		for _, st := range g.Stages {
			for _, j := range st.Jobs {
				if !yield(j) {
					return
				}
			}
		}
	}
}

// NeedsLayers arranges jobs into DAG columns: a job with needs sits one layer
// right of its deepest need; a job without needs sits one layer right of the
// deepest job of all earlier stages (first stage: layer 0).
func NeedsLayers(stages []model.Stage) [][]model.Job {
	layerOf := map[string]int{}
	var layers [][]model.Job
	deepest := -1 // deepest layer among jobs of earlier stages
	for _, st := range stages {
		stageDeepest := deepest
		for _, j := range st.Jobs {
			l := needsLayer(j, layerOf, deepest)
			layerOf[j.Name] = l
			stageDeepest = max(stageDeepest, l)
			for len(layers) <= l {
				layers = append(layers, nil)
			}
			layers[l] = append(layers[l], j)
		}
		deepest = stageDeepest
	}
	return layers
}

// needsLayer is one layer right of j's deepest known need, or one right of
// deepest when none of its needs is placed yet.
func needsLayer(j model.Job, layerOf map[string]int, deepest int) int {
	l, found := 0, false
	for _, n := range j.Needs {
		if nl, ok := layerOf[n]; ok {
			l, found = max(l, nl+1), true
		}
	}
	if !found {
		return deepest + 1
	}
	return l
}

func buildColumns(g model.PipelineGraph, needs bool) []column {
	var cols []column
	if g.Upstream != nil {
		cols = append(cols, column{title: "upstream", kind: kindUpstream, cells: []cell{{kind: kindUpstream, ref: *g.Upstream}}})
	}
	if needs {
		cols = append(cols, needsColumns(g)...)
	} else {
		cols = append(cols, stageColumns(g)...)
	}
	if len(g.Downstream) > 0 {
		c := column{title: "downstream", kind: kindDownstream}
		for _, r := range g.Downstream {
			c.cells = append(c.cells, cell{kind: kindDownstream, ref: r})
		}
		cols = append(cols, c)
	}
	return cols
}

func jobCells(jobs []model.Job) []cell {
	cells := make([]cell, 0, len(jobs))
	for _, j := range jobs {
		cells = append(cells, cell{job: j})
	}
	return cells
}

func needsColumns(g model.PipelineGraph) []column {
	var cols []column
	for i, jobs := range NeedsLayers(g.Stages) {
		cols = append(cols, column{title: fmt.Sprintf("layer %d", i+1), cells: jobCells(jobs)})
	}
	return cols
}

func stageColumns(g model.PipelineGraph) []column {
	var cols []column
	for _, st := range g.Stages {
		cols = append(cols, column{title: st.Name, status: st.Status, cells: jobCells(st.Jobs)})
	}
	return cols
}

// colWidth is clamp((width - gaps) / columns, 19, 32).
func colWidth(width, cols int) int {
	if cols < 1 {
		return minColW
	}
	return min(max((width-(cols-1)*gapW)/cols, minColW), maxColW)
}

// visibleCols is how many columns of width w fit; when they do not all fit,
// one cell at each edge is reserved for the ◂/▸ markers.
func visibleCols(width, cols, w int) (n int, scrolling bool) {
	if cols*w+(cols-1)*gapW <= width {
		return cols, false
	}
	return max((width-2+gapW)/(w+gapW), 1), true
}

// scrollTo moves off the minimal amount so sel stays within [off, off+n).
func scrollTo(off, sel, n int) int {
	if sel < off {
		return sel
	}
	if sel >= off+n {
		return sel - n + 1
	}
	return off
}

func shortProject(p string) string {
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[i+1:]
	}
	return p
}

// refLabel names a linked pipeline whose project is unknown (inaccessible refs
// come without one) as "pipeline #<iid>", optionally " via <source job>".
func refLabel(r model.PipelineRef, via bool) string {
	l := r.Project
	if l == "" {
		l = fmt.Sprintf("pipeline #%d", r.IID)
		if via && r.SourceJob != "" {
			l += " via " + r.SourceJob
		}
	}
	return l
}

// noAccess is the warning shown in place of a pipeline the token cannot read.
func noAccess(r model.PipelineRef) string {
	return theme.Warn.Render("no access · " + refLabel(r, true))
}

// renderSummaryHeader renders the 1-line pipeline summary strip above the graph.
func renderSummaryHeader(g model.PipelineGraph, fallbackIID int, needs bool, width, frame int) string {
	if width <= 0 {
		return ""
	}
	p := g.Pipeline
	core := summaryCore(p, fallbackIID, frame)
	modeTag := "[STAGES]"
	if needs {
		modeTag = "[NEEDS]"
	}
	modeBadge := theme.Accent.Bold(true).Render(modeTag)
	right := statusCounters(g) + "  " + modeBadge
	rightW := ansi.StringWidth(right)
	if width <= rightW+2 {
		return ansi.Truncate(core+" "+modeBadge, width, "…")
	}
	left := summaryLeft(core, summaryMeta(p), p.Title, width-rightW-2)
	gap := max(width-ansi.StringWidth(left)-rightW, 1)
	return ansi.Truncate(left+strings.Repeat(" ", gap)+right, width, "…")
}

// statusCounters is the passed, failed, running and other job counts.
func statusCounters(g model.PipelineGraph) string {
	var passed, failed, running, other int
	for j := range allJobs(g) {
		switch j.Status {
		case model.StatusSuccess:
			passed++
		case model.StatusFailed:
			failed++
		case model.StatusRunning:
			running++
		default:
			other++
		}
	}
	cnt := func(n int, sym string, st lipgloss.Style) string {
		text := fmt.Sprintf("%s%d", sym, n)
		if n == 0 {
			return theme.Dim.Render(text)
		}
		return st.Render(text)
	}
	return strings.Join([]string{
		cnt(passed, "✓", theme.OK),
		cnt(failed, "✕", theme.StatusStyle(model.StatusFailed)),
		cnt(running, "●", theme.StatusStyle(model.StatusRunning)),
		cnt(other, "○", theme.Dim),
	}, " ")
}

// summaryCore is the status, number, ref and short SHA of the pipeline.
func summaryCore(p model.Pipeline, fallbackIID, frame int) string {
	iid := p.IID
	if iid == 0 {
		iid = fallbackIID
	}
	stStr := theme.StatusStyle(p.Status).Render(theme.StatusIcon(p.Status, frame) + " " + statusLabel(p.Status))
	core := stStr + " " + lipgloss.NewStyle().Bold(true).Render(fmt.Sprintf("#%d", iid))
	if p.Ref != "" {
		core += " " + theme.Accent.Render(p.Ref)
	}
	if p.SHA != "" {
		core += " " + theme.Dim.Render(p.SHA)
	}
	return core
}

// summaryMeta is the dim author, source and duration, or "".
func summaryMeta(p model.Pipeline) string {
	var parts []string
	if p.Author != "" {
		parts = append(parts, "@"+p.Author)
	}
	if p.Source != "" {
		parts = append(parts, p.Source)
	}
	if p.Duration > 0 {
		parts = append(parts, textfmt.Short(p.Duration))
	}
	if len(parts) == 0 {
		return ""
	}
	return theme.Dim.Render(strings.Join(parts, " · "))
}

// summaryLeft fits as much of core, title and meta as maxLeft cells allow, in
// that order of importance for core, then meta, then title.
func summaryLeft(core, meta, title string, maxLeft int) string {
	coreW := ansi.StringWidth(core)
	fixedW := coreW
	if meta != "" {
		fixedW += 2 + ansi.StringWidth(meta)
	}
	withMeta := func(s string) string {
		if meta == "" {
			return s
		}
		return s + "  " + meta
	}
	switch {
	case title != "" && maxLeft-fixedW-2 >= 6:
		return withMeta(core + "  " + ansi.Truncate(title, maxLeft-fixedW-2, "…"))
	case fixedW <= maxLeft:
		return withMeta(core)
	case coreW <= maxLeft:
		return core
	}
	return ansi.Truncate(core, max(maxLeft, 1), "…")
}

// renderDepLegend renders the 1-line upstream/downstream legend under the columns.
func renderDepLegend(c cell, hasCell bool, deps depRelations, width int) string {
	if width <= 0 || !hasCell || c.kind != kindJob {
		return ""
	}
	upStyle := lipgloss.NewStyle().Foreground(theme.ColorRunning)
	up := "-"
	if len(deps.upList) > 0 {
		up = strings.Join(deps.upList, ", ")
	}
	down := "-"
	if len(deps.downList) > 0 {
		down = strings.Join(deps.downList, ", ")
	}
	line := " " + upStyle.Render("◀") + " " + theme.Dim.Render("needs:") + " " + up +
		"   " + theme.Accent.Render("▶") + " " + theme.Dim.Render("dependents:") + " " + down
	return ansi.Truncate(line, width, "…")
}

// cellLines renders the two content lines of a cell into exactly w cells.
func cellLines(c cell, w, frame int) (string, string) {
	dot := theme.Dim.Render(" · ")
	switch c.kind {
	case kindUpstream, kindDownstream:
		r := c.ref
		if r.Unavailable {
			return textfmt.FitEllipsis(theme.Warn.Render("⊘ no access"), w), textfmt.FitEllipsis(theme.Dim.Render(ansi.Truncate(refLabel(r, true), w, "…")), w)
		}
		name := fmt.Sprintf("#%d", r.IID)
		if c.kind == kindDownstream && r.SourceJob != "" {
			name = r.SourceJob
		}
		sub := fmt.Sprintf("#%d · %s", r.IID, shortProject(r.Project))
		return textfmt.FitEllipsis(theme.StatusStyle(r.Status).Render(theme.StatusIcon(r.Status, frame))+" "+ansi.Truncate(name, w-2, "…"), w),
			textfmt.FitEllipsis("  "+theme.Dim.Render(ansi.Truncate(sub, w-2, "…")), w)
	}
	j := c.job
	l1 := theme.StatusStyle(j.Status).Render(theme.StatusIcon(j.Status, frame)) + " " + ansi.Truncate(j.Name, w-2, "…")
	var parts []string
	switch {
	case j.Bridge && j.Downstream != nil:
		if j.Downstream.Unavailable {
			parts = append(parts, noAccess(*j.Downstream))
		} else {
			parts = append(parts, theme.Dim.Render(fmt.Sprintf("#%d · %s", j.Downstream.IID, shortProject(j.Downstream.Project))))
		}
	case j.Duration > 0:
		parts = append(parts, theme.Dim.Render(textfmt.Short(j.Duration)))
	}
	if j.AllowFailure {
		parts = append(parts, theme.Warn.Render("allowed to fail"))
	}
	if j.ManualConfirm != "" {
		parts = append(parts, theme.Dim.Render("manual · confirm"))
	}
	return textfmt.FitEllipsis(l1, w), textfmt.FitEllipsis("  "+ansi.Truncate(strings.Join(parts, dot), w-2, "…"), w)
}

// renderColumn draws one bordered column of width w showing cells
// [vOff, vOff+rows); sel is the selected cell index or -1.
func renderColumn(c column, w, sel, vOff, rows, frame int, deps depRelations) []string {
	dashed := c.kind != kindJob
	h, v, tl, tr, bl, br, ml, mr := "─", "│", "┌", "┐", "└", "┘", "├", "┤"
	if dashed {
		h, v = "┄", "┆"
	}
	bs := theme.Border
	if sel >= 0 {
		bs = theme.Accent
	}
	inner := w - 4
	head := columnHeader(c, inner, frame)
	lines := []string{
		bs.Render(tl + strings.Repeat(h, w-2) + tr),
		bs.Render(v) + " " + head + " " + bs.Render(v),
		bs.Render(ml + strings.Repeat(h, w-2) + mr),
	}
	upStyle := lipgloss.NewStyle().Foreground(theme.ColorRunning)
	for i := vOff; i < len(c.cells) && i < vOff+rows; i++ {
		ce := c.cells[i]
		l1, l2 := cellLines(ce, inner, frame)
		m := " "
		if i == sel {
			m = theme.Accent.Render("▌")
			l1 = lipgloss.NewStyle().Bold(true).Render(l1)
		}
		r1 := " "
		if ce.kind == kindJob && i != sel {
			switch {
			case deps.upstream[ce.job.Name]:
				r1 = upStyle.Render("◀")
			case deps.downstream[ce.job.Name]:
				r1 = theme.Accent.Render("▶")
			}
		}
		lines = append(lines, bs.Render(v)+m+l1+r1+bs.Render(v), bs.Render(v)+m+l2+" "+bs.Render(v))
	}
	return append(lines, bs.Render(bl+strings.Repeat(h, w-2)+br))
}

func columnHeader(c column, inner, frame int) string {
	base := titleWithIcon(c, frame)
	if c.kind != kindJob {
		return textfmt.FitEllipsis(base, inner)
	}
	var maxDur time.Duration
	for _, ce := range c.cells {
		if ce.job.Duration > maxDur {
			maxDur = ce.job.Duration
		}
	}
	count := len(c.cells)
	if maxDur > 0 {
		full := base + theme.Dim.Render(fmt.Sprintf(" (%d) · %s", count, textfmt.Short(maxDur)))
		if ansi.StringWidth(full) <= inner {
			return textfmt.FitEllipsis(full, inner)
		}
		compact := base + theme.Dim.Render(fmt.Sprintf(" (%d)·%s", count, textfmt.Short(maxDur)))
		if ansi.StringWidth(compact) <= inner {
			return textfmt.FitEllipsis(compact, inner)
		}
		return textfmt.FitEllipsis(full, inner)
	}
	return textfmt.FitEllipsis(base+theme.Dim.Render(fmt.Sprintf(" (%d)", count)), inner)
}

func titleWithIcon(c column, frame int) string {
	if c.status == "" {
		return lipgloss.NewStyle().Bold(true).Render(c.title)
	}
	return theme.StatusStyle(c.status).Render(theme.StatusIcon(c.status, frame)) + " " + lipgloss.NewStyle().Bold(true).Render(c.title)
}

// joinColumns lays the rendered columns side by side with arrows on the first
// job row (line index 3) and pads to the tallest column.
func joinColumns(cols [][]string, w int) []string {
	height := 0
	for _, c := range cols {
		height = max(height, len(c))
	}
	out := make([]string, height)
	blank := strings.Repeat(" ", w)
	for y := range out {
		var b strings.Builder
		for i, c := range cols {
			if i > 0 {
				b.WriteString(columnGap(y))
			}
			if y < len(c) {
				b.WriteString(c[y])
			} else {
				b.WriteString(blank)
			}
		}
		out[y] = b.String()
	}
	return out
}

// columnGap is the space between two columns; the arrow sits on the header row.
func columnGap(y int) string {
	if y == frameRows-1 {
		return theme.Dim.Render(" ─▶ ")
	}
	return strings.Repeat(" ", gapW)
}

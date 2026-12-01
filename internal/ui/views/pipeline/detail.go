package pipeline

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/textfmt"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

func statusLabel(s model.Status) string {
	if s == model.StatusSuccess {
		return "passed"
	}
	return string(s)
}

func statusPill(s model.Status, frame int) string {
	st := lipgloss.NewStyle().Background(theme.StatusColor(s)).Foreground(theme.ColorOnAccent).Bold(true)
	return st.Render(" " + theme.StatusIcon(s, frame) + " " + statusLabel(s) + " ")
}

func actionHint(key, label string, enabled bool) string {
	if !enabled {
		return theme.Dim.Render(key + " " + label)
	}
	return theme.Key.Render(key) + " " + label
}

// detailContent is what the detail box shows for the selected cell, before it
// is fitted to a size.
type detailContent struct {
	title     string
	rows      []string // key/value rows, in priority order
	hint      string   // the action hint line
	tailJobID int      // job whose cached log tail fills spare rows, or 0
}

// kvFormat lays out one "key  value" row of the detail box.
type kvFormat struct{ keyW, valW int }

func newKVFormat(inner int) kvFormat {
	keyW := min(detailKeyWidth, max(inner/2, 1))
	return kvFormat{keyW: keyW, valW: max(inner-keyW, 1)}
}

func (f kvFormat) row(k, val string) string {
	return theme.Dim.Render(textfmt.FitEllipsis(k, f.keyW)) + ansi.Truncate(val, f.valW, "…")
}

var bold = lipgloss.NewStyle().Bold(true)

func (v *View) renderDetail(width, height int) []string {
	if height <= 0 || width <= 0 {
		return nil
	}
	if height < 3 || width < 4 {
		return blankLines(width, height)
	}
	return v.frameDetail(v.detailFor(newKVFormat(boxInnerWidth(width))), width, height)
}

// detailFor builds the content for the selected cell.
func (v *View) detailFor(kv kvFormat) detailContent {
	c, ok := v.current()
	switch {
	case !ok:
		return detailContent{}
	case c.kind == kindUpstream:
		return v.upstreamDetail(c.ref, kv)
	case c.kind == kindDownstream:
		return v.downstreamDetail(c.ref, kv)
	}
	return v.jobDetail(c.job, kv)
}

func (v *View) upstreamDetail(r model.PipelineRef, kv kvFormat) detailContent {
	proj := r.Project
	if r.Unavailable {
		proj = noAccess(r)
	}
	return detailContent{
		title: "upstream",
		rows: []string{
			statusPill(r.Status, v.frame) + "  " + bold.Render(fmt.Sprintf("#%d", r.IID)),
			kv.row("project", proj),
			kv.row("source", theme.Dim.Render("triggered this pipeline; enter or u opens it")),
		},
		hint: actionHint("enter", "open upstream", !r.Unavailable),
	}
}

func (v *View) downstreamDetail(r model.PipelineRef, kv kvFormat) detailContent {
	head := statusPill(r.Status, v.frame)
	if r.SourceJob != "" {
		head += "  " + bold.Render(r.SourceJob)
	}
	target := fmt.Sprintf("%s #%d", r.Project, r.IID)
	if r.Unavailable {
		target = noAccess(r)
	}
	return detailContent{
		title: "downstream",
		rows: []string{
			head,
			kv.row("downstream", target),
			kv.row("info", theme.Dim.Render("enter opens the downstream graph")),
		},
		hint: actionHint("enter", "open downstream", !r.Unavailable),
	}
}

func (v *View) jobDetail(j model.Job, kv kvFormat) detailContent {
	rows := append([]string{v.jobHead(j)}, v.jobKV(j, kv)...)
	c := detailContent{title: j.Name, rows: append(rows, jobExtras(j, kv)...), hint: v.jobHints(j)}
	if !j.Bridge {
		c.tailJobID = j.ID
	}
	return c
}

// jobHead is the status pill with the live duration and queue time.
func (v *View) jobHead(j model.Job) string {
	head := statusPill(j.Status, v.frame)
	if dur := liveDuration(j, true, v.clock()); dur > 0 {
		head += "  " + bold.Render(textfmt.Short(dur))
	}
	if j.QueuedDuration > 0 {
		head += "  " + theme.Dim.Render("queued ") + textfmt.Short(j.QueuedDuration)
	}
	return head
}

// dashIfEmpty shows a dim dash for an empty value.
func dashIfEmpty(s string) string {
	if s == "" {
		return theme.Dim.Render("-")
	}
	return textfmt.OrDash(s)
}

func (v *View) jobKV(j model.Job, kv kvFormat) []string {
	deps := computeDeps(v.graph, j.Name)
	artifacts := ""
	if len(j.Artifacts) > 0 {
		artifacts = strings.Join(j.Artifacts, ", ")
	}
	return []string{
		kv.row("stage", dashIfEmpty(j.Stage)),
		kv.row("runner", dashIfEmpty(j.Runner)),
		kv.row("needs", listOrDash(j.Needs)),
		kv.row("dependents", listOrDash(deps.downList)),
		kv.row("artifacts", dashIfEmpty(artifacts)),
	}
}

// listOrDash shows items in the accent colour, or a dim dash when there are none.
func listOrDash(items []string) string {
	if len(items) == 0 {
		return theme.Dim.Render("-")
	}
	return theme.Accent2.Render(strings.Join(items, ", "))
}

// jobExtras are the rows after the fixed ones, in priority order: failure,
// confirm, downstream, coverage, allow fail. When stacked at detailLines (10),
// the first extra row fills the sixth KV slot; taller docks (side-by-side)
// display every present extra row before the recent output.
func jobExtras(j model.Job, kv kvFormat) []string {
	var extras []string
	if j.FailureMessage != "" {
		extras = append(extras, kv.row("failure", theme.StatusStyle(model.StatusFailed).Render(j.FailureMessage)))
	}
	if j.ManualConfirm != "" {
		extras = append(extras, kv.row("confirm", theme.Warn.Render(j.ManualConfirm)))
	}
	if j.Bridge {
		extras = append(extras, kv.row("downstream", bridgeTarget(j)))
	}
	if j.HasCoverage {
		extras = append(extras, kv.row("coverage", fmt.Sprintf("%.1f%%", j.Coverage)))
	}
	if j.AllowFailure || len(extras) == 0 {
		extras = append(extras, kv.row("allow fail", allowFailure(j.AllowFailure)))
	}
	return extras
}

func allowFailure(allowed bool) string {
	if allowed {
		return theme.Warn.Render("yes")
	}
	return theme.Dim.Render("no")
}

// bridgeTarget describes the pipeline a bridge job triggered.
func bridgeTarget(j model.Job) string {
	switch d := j.Downstream; {
	case d == nil:
		return theme.Dim.Render("not started")
	case d.Unavailable:
		return noAccess(*d)
	default:
		return fmt.Sprintf("%s #%d ", d.Project, d.IID) + theme.StatusStyle(d.Status).Render(statusLabel(d.Status))
	}
}

func (v *View) jobHints(j model.Job) string {
	if j.Bridge {
		canOpen := j.Downstream != nil && !j.Downstream.Unavailable
		return strings.Join([]string{
			actionHint("enter", "open downstream", canOpen),
			actionHint("r", "retry", false),
			actionHint("c", "cancel", false),
			actionHint("p", "play", false),
		}, "  ")
	}
	w := v.deps.CanWrite
	return strings.Join([]string{
		actionHint("enter", "logs", true),
		actionHint("d", "download", true),
		actionHint("t", "tail", j.ID > 0),
		actionHint("r", "retry", w && jobRetryable(j)),
		actionHint("c", "cancel", w && jobCancelable(j)),
		actionHint("p", "play", w && jobPlayable(j)),
	}, "  ")
}

// frameDetail draws content in a box of exactly width x height (at least 4x3).
func (v *View) frameDetail(c detailContent, width, height int) []string {
	inner := boxInnerWidth(width)
	bodyH := height - 2
	hint := c.hint
	if v.err != nil {
		hint = theme.Warn.Render(ansi.Truncate("⚠ "+ui.ErrText(v.err), inner, "…"))
	}
	contentCap := max(bodyH-1, 0)
	body := append(make([]string, 0, bodyH), c.rows[:min(len(c.rows), contentCap)]...)
	if c.tailJobID > 0 {
		body = append(body, v.recentOutput(c.tailJobID, contentCap-len(body), inner)...)
	}
	for len(body) < contentCap {
		body = append(body, "")
	}
	body = append(body, hint)

	out := make([]string, 0, height)
	out = append(out, renderBoxTop(c.title, width, theme.Border))
	for _, line := range body[:bodyH] {
		out = append(out, boxRow(line, width))
	}
	return append(out, boxBottom(width))
}

// recentOutput fills spare rows above the action hints with the cached log
// tail of the job. It never fetches.
func (v *View) recentOutput(jobID, spare, inner int) []string {
	if spare < 2 {
		return nil
	}
	var out []string
	if spare >= 3 {
		out = append(out, "")
		spare--
	}
	label := "recent output "
	rule := strings.Repeat("─", max(inner-ansi.StringWidth(label), 0))
	out = append(out, theme.Dim.Render(label)+theme.Border.Render(rule))
	cached := v.cachedTailLines(jobID, spare-1, inner)
	if len(cached) == 0 {
		return append(out, theme.Dim.Render("t to load log tail"))
	}
	return append(out, cached...)
}

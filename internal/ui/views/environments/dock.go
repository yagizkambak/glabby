package environments

import (
	"context"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/gitlab"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/modal"
	"gitlab.com/yagizkambak/glabby/internal/ui/textfmt"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

// dockItems are the deployments shown in the dock: the cache, or the list's
// last deployment while the cache is still loading.
func (v *View) dockItems(env model.Environment) []model.Deployment {
	if e := v.cache[env.Name]; e != nil && e.err == nil && !e.fetching {
		return e.items
	}
	if env.Last != nil {
		return []model.Deployment{*env.Last}
	}
	return nil
}

func (v *View) dockCursor(items []model.Deployment) int {
	return max(min(v.dockSel, len(items)-1), 0)
}

// liveIndex is the index of the live deployment (the newest successful one), or -1.
func liveIndex(items []model.Deployment) int {
	for i, d := range items {
		if d.Status == statusSuccess {
			return i
		}
	}
	return -1
}

// rollbackTargets are the successful deployments older than the live one.
func rollbackTargets(items []model.Deployment) []model.Deployment {
	live := liveIndex(items)
	if live < 0 {
		return nil
	}
	var out []model.Deployment
	for _, d := range items[live+1:] {
		if d.Status == statusSuccess {
			out = append(out, d)
		}
	}
	return out
}

// approvalTarget is the blocked deployment under the dock cursor, else the first blocked one.
func approvalTarget(items []model.Deployment, cursor int) (model.Deployment, bool) {
	if cursor >= 0 && cursor < len(items) && items[cursor].Status == statusBlocked {
		return items[cursor], true
	}
	for _, d := range items {
		if d.Status == statusBlocked {
			return d, true
		}
	}
	return model.Deployment{}, false
}

func (v *View) startRollback(env model.Environment, ok bool) tea.Cmd {
	if cmd, ok := v.writable(ok); !ok {
		return cmd
	}
	items := v.dockItems(env)
	cur := v.dockCursor(items)
	if cur >= len(items) || len(items) == 0 {
		return ui.Toast("no deployments to roll back to")
	}
	d := items[cur]
	live := liveIndex(items)
	switch {
	case cur == live:
		return ui.Toast(fmt.Sprintf("#%d is live; pick an older successful deployment", d.IID))
	case d.Status != statusSuccess:
		return ui.Toast(fmt.Sprintf("cannot roll back to a %s deployment", d.Status))
	case live < 0 || cur < live:
		return ui.Toast("no live deployment to roll back from")
	}
	liveD := items[live]
	target := lipgloss.NewStyle().Bold(true).Foreground(theme.ColorAccent).
		Render(fmt.Sprintf("target #%d %s %s · %s", d.IID, textsafe.Ident(d.Ref), d.SHA, v.age(d.CreatedAt)))
	body := fmt.Sprintf("Re-deploy #%d to %s?\n\nlive #%d %s %s\n%s\n\nRuns the deploy job of pipeline #%d again.",
		d.IID, textsafe.Ident(env.Name), liveD.IID, textsafe.Ident(liveD.Ref), liveD.SHA, target, d.PipelineID)
	c := modal.NewConfirm("rollback "+textsafe.Ident(env.Name), body)
	c.ConfirmLabel, c.CancelLabel = "Rollback", "Cancel"
	v.pending.Ask(c, func() tea.Cmd {
		return v.write(env.Name, fmt.Sprintf("rolling back %s to #%d", env.Name, d.IID),
			func(ctx context.Context, c gitlab.Client, project string) error {
				_, err := c.RollbackDeployment(ctx, project, d)
				return err
			})
	})
	return nil
}

// dock renders the deployments and approval boxes for the selected environment.
// When height is short the approval box goes first, then the whole dock.
func (v *View) dock(width, height int) []string {
	env, ok := v.selected()
	if !ok || width < 8 {
		return nil
	}
	avail := height - chromeLines
	lw := width // left box width
	if width >= sideBySideMin {
		lw = width - 1 - approvalBoxW
	}
	left, right := v.deploymentsBox(env, lw-4), v.approvalBox(env)
	if width >= sideBySideMin {
		if avail-leftBoxH < minListRows {
			return nil
		}
		l, r := boxLines(left.title, left.right, left.lines, lw, leftBoxH), boxLines(right.title, "", right.lines, approvalBoxW, leftBoxH)
		out := make([]string, leftBoxH)
		for i := range out {
			out[i] = l[i] + " " + r[i]
		}
		return out
	}
	switch {
	case avail-leftBoxH-rightBoxH >= minListRows:
		return append(boxLines(left.title, left.right, left.lines, width, leftBoxH),
			boxLines(right.title, "", right.lines, width, rightBoxH)...)
	case avail-leftBoxH >= minListRows:
		return boxLines(left.title, left.right, left.lines, width, leftBoxH)
	}
	return nil
}

type boxContent struct {
	title, right string
	lines        []string
}

// deploymentsBox lists the last deployments with live/rollback/waiting notes.
func (v *View) deploymentsBox(env model.Environment, w int) boxContent {
	b := boxContent{title: env.Name + " · deployments", right: "enter job log"}
	e := v.cache[env.Name]
	switch {
	case e != nil && e.fetching && env.Last == nil:
		b.lines = []string{theme.Dim.Render("loading…")}
		return b
	case e != nil && e.err != nil:
		b.lines = []string{theme.Warn.Render("⚠ " + ui.ErrText(e.err))}
		return b
	}
	items := v.dockItems(env)
	if len(items) == 0 {
		b.lines = []string{theme.Dim.Render("no deployments yet")}
		return b
	}
	cur := v.dockCursor(items)
	live := liveIndex(items)
	targetOK := cur > live && live >= 0 && items[cur].Status == statusSuccess
	notes := make([]string, len(items))
	noteW := 0
	for i, d := range items {
		switch {
		case d.Status == statusBlocked:
			notes[i] = theme.Warn.Render(fmt.Sprintf("← waits for %d approvals", max(env.ApprovalsNeeded-d.ApprovalsGiven, 1)))
		case i == live:
			notes[i] = theme.Accent.Bold(true).Render("◆ live now")
		case i == cur && targetOK:
			notes[i] = theme.Dim.Render("↺ rollback target")
		}
		noteW = max(noteW, ansi.StringWidth(notes[i]))
	}
	// The ref gets what the fixed cells and the longest note leave over.
	refW := min(max(w-dockFixedW-noteW, minRefW), maxRefW)
	for i, d := range items {
		marker := "  "
		if i == cur && v.dockFocus {
			marker = theme.Accent.Render("▌ ")
		}
		st := model.Status(d.Status)
		icon := theme.StatusIcon(st, v.frame)
		if d.Status == statusBlocked {
			icon = "⚑"
		}
		status := deployStatusStyle(&d).Render(icon + " " + d.Status)
		refSha := ansi.Truncate(d.Ref, max(refW-ansi.StringWidth(d.SHA)-1, 3), "…") + " " + d.SHA
		b.lines = append(b.lines, marker+padTo(theme.Dim.Render(fmt.Sprintf("#%d", d.IID)), iidW)+" "+
			padTo(status, statusW)+" "+padTo(theme.Accent2.Render(refSha), refW)+" "+padTo(theme.Dim.Render(v.age(d.CreatedAt)), ageW)+" "+notes[i])
	}
	return b
}

// approvalBox shows the approval rules and the deployment waiting on them.
func (v *View) approvalBox(env model.Environment) boxContent {
	b := boxContent{title: "approval"}
	if env.ApprovalsNeeded == 0 {
		b.lines = []string{theme.Dim.Render("no approval rules")}
		return b
	}
	groups := strings.Join(env.ApproverGroups, ", ")
	req := fmt.Sprintf("required %d approvals", env.ApprovalsNeeded)
	if groups != "" {
		req += " from " + groups
	}
	b.lines = append(b.lines, req)
	items := v.dockItems(env)
	target, waiting := approvalTarget(items, v.dockCursor(items))
	approved := theme.Dim.Render("approved ○ none yet")
	if waiting && target.ApprovalsGiven > 0 {
		approved = fmt.Sprintf("approved %d of %d", target.ApprovalsGiven, env.ApprovalsNeeded)
	}
	b.lines = append(b.lines, approved)
	if waiting {
		b.lines = append(b.lines, theme.Warn.Render(fmt.Sprintf("waiting deploy #%d · %s %s", target.IID, target.Ref, target.SHA)))
	} else {
		b.lines = append(b.lines, theme.Dim.Render("no deployment waiting"))
	}
	hint := theme.Accent.Render("a") + theme.Dim.Render(" approve  ") + theme.Accent.Render("x") + theme.Dim.Render(" reject with comment")
	if !v.deps.CanWrite {
		hint = theme.Dim.Render("a approve  x reject with comment")
	}
	b.lines = append(b.lines, hint)
	return b
}

// boxLines draws a framed box of exactly w x h cells with a title and an
// optional top-right label.
func boxLines(title, right string, lines []string, w, h int) []string {
	if w < 8 || h < 2 {
		return nil
	}
	inner := w - 4
	// Reserve the right label first; drop it when the title would get too little room.
	tail := "─┐"
	if right != "" {
		if t := " " + ansi.Truncate(right, max(w/2, 1), "…") + " ─┐"; w-4-ansi.StringWidth(t) >= minBoxTitleW {
			tail = t
		}
	}
	head := "┌─ " + ansi.Truncate(title, max(w-4-ansi.StringWidth(tail), 1), "…") + " "
	fill := max(w-ansi.StringWidth(head)-ansi.StringWidth(tail), 0)
	out := []string{theme.Border.Render(head + strings.Repeat("─", fill) + tail)}
	for i := range h - 2 {
		s := ""
		if i < len(lines) {
			s = lines[i]
		}
		out = append(out, theme.Border.Render("│ ")+textfmt.Fit(s, inner)+theme.Border.Render(" │"))
	}
	return append(out, theme.Border.Render("└"+strings.Repeat("─", w-2)+"┘"))
}

// rollbackReady reports whether the dock cursor sits on a valid rollback target.
func (v *View) rollbackReady() bool {
	env, ok := v.selected()
	if !ok {
		return false
	}
	items := v.dockItems(env)
	if len(items) == 0 {
		return false
	}
	cur, live := v.dockCursor(items), liveIndex(items)
	return live >= 0 && cur > live && items[cur].Status == statusSuccess
}

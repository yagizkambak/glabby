package mergerequests

import (
	"context"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"gitlab.com/yagizkambak/glabby/internal/gitlab"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/form"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/modal"
)

// Merge form field keys.
const (
	fieldSquash = "squash"
	fieldDelete = "delete"
	fieldWhen   = "when"
)

// prompt is the inline text input behind `/`, `A`, `V` and `L`.
type prompt struct {
	label string // "/", "author", "reviewer" or "label"
	buf   string
	orig  string // search text to restore on esc
}

func (v *View) inputKey(m tea.KeyMsg) tea.Cmd {
	p := v.input
	switch m.Type {
	case tea.KeyEsc:
		v.input = nil
		if p.label == "/" {
			v.query, v.cur.Sel = p.orig, 0
		}
	case tea.KeyEnter:
		v.input = nil
		v.applyPrompt(p)
	case tea.KeyBackspace:
		if r := []rune(p.buf); len(r) > 0 {
			p.buf = string(r[:len(r)-1])
		}
	case tea.KeyCtrlU:
		p.buf = ""
	case tea.KeySpace:
		p.buf += " "
	case tea.KeyRunes:
		p.buf += textsafe.Typed(m.Runes)
	}
	if p.label == "/" && v.input != nil {
		v.query, v.cur.Sel = p.buf, 0
	}
	return nil
}

func (v *View) applyPrompt(p *prompt) {
	val := strings.TrimSpace(p.buf)
	switch p.label {
	case "/":
		v.query, v.cur.Sel = val, 0
	case "author":
		v.author = val
	case "reviewer":
		v.reviewer = val
	case "label":
		v.label = val
	}
	if p.label != "/" {
		v.reset()
	}
}

func (v *View) startMerge() tea.Cmd {
	mr, cmd, ok := v.target()
	if !ok {
		return cmd
	}
	// Squash and delete-branch start from the project's settings; a merge that
	// waits for a running pipeline is the natural default.
	running := mr.Pipeline != nil && !mr.Pipeline.Status.Terminal() && mr.Pipeline.Status != model.StatusManual
	v.mergeTarget = mr
	fields := []form.Field{
		{Key: fieldDelete, Label: "delete source branch", Kind: form.KindBool, Bool: mr.RemoveSourceBranch},
		{Key: fieldWhen, Label: "when pipeline succeeds", Kind: form.KindBool, Bool: running},
	}
	if !mr.SquashReadOnly { // a read-only squash is fixed by the project, so it is not offered
		fields = append([]form.Field{{Key: fieldSquash, Label: "squash", Kind: form.KindBool, Bool: mr.SquashOnMerge}}, fields...)
	}
	title := fmt.Sprintf("Merge !%d", mr.IID)
	if mr.SquashReadOnly {
		title += fmt.Sprintf(" · squash %s (project)", yesNo(mr.SquashOnMerge))
	}
	v.mergeForm = form.New(title, fields, false)
	v.mergeForm.SubmitLabel = "Merge"
	return nil
}

func (v *View) formKey(m tea.KeyMsg) tea.Cmd {
	submitted, canceled := v.mergeForm.Update(m)
	switch {
	case canceled:
		v.mergeForm = nil
	case submitted:
		vals, _, _ := v.mergeForm.Values()
		v.mergeForm = nil
		opt := gitlab.MergeOptions{
			Squash:               vals[fieldSquash] == true,
			RemoveSourceBranch:   vals[fieldDelete] == true,
			WhenPipelineSucceeds: vals[fieldWhen] == true,
		}
		mr := v.mergeTarget
		if mr.SquashReadOnly {
			opt.Squash = mr.SquashOnMerge
		}
		project, client := v.deps.Project, v.deps.Client
		body := fmt.Sprintf("Merge !%d (%s) into %s?\nsquash: %s   delete source branch: %s   when pipeline succeeds: %s",
			mr.IID, textsafe.Ident(mr.Source), textsafe.Ident(mr.Target), yesNo(opt.Squash), yesNo(opt.RemoveSourceBranch), yesNo(opt.WhenPipelineSucceeds))
		done := fmt.Sprintf("merged !%d", mr.IID)
		if opt.WhenPipelineSucceeds {
			done = fmt.Sprintf("!%d will merge when the pipeline succeeds", mr.IID)
		}
		c := modal.NewConfirm(fmt.Sprintf("Merge !%d", mr.IID), body)
		c.ConfirmLabel = "Merge"
		v.ask(c, done, nil, func(ctx context.Context) error { return client.MergeMergeRequest(ctx, project, mr.IID, opt) })
	}
	return nil
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

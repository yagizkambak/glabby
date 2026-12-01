package joblog

import (
	"context"
	"fmt"

	tea "github.com/charmbracelet/bubbletea"

	"gitlab.com/yagizkambak/glabby/internal/telemetry"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/modal"
)

// buriedMsg tells this view that the new job's log is about to cover it.
type buriedMsg struct{}

func (v *View) startRetry() tea.Cmd {
	if !v.deps.CanWrite {
		return ui.ReadOnlyToast()
	}
	deps, project, jobID, name := v.deps, v.project, v.jobID, v.name
	v.pending.Ask(modal.NewConfirm("Retry job", fmt.Sprintf("Retry job %s (#%d)?", name, jobID)), func() tea.Cmd {
		return func() tea.Msg { return retryJob(deps, project, jobID, name) }
	})
	return nil
}

// retryJob retries the job and opens the new job's log when GitLab made one.
func retryJob(deps ui.Deps, project string, jobID int, name string) tea.Msg {
	ctx, cancel := context.WithTimeout(context.Background(), actionTimeout)
	defer cancel()
	next, err := deps.Client.RetryJob(ctx, project, jobID)
	if err != nil {
		return ui.ToastMsg{Text: ui.ErrText(err)}
	}
	toastCmd := ui.ActionToast(fmt.Sprintf("retried job %s", name), telemetry.ActionRetryJob)
	if next.ID > 0 && next.ID != jobID {
		nextName := next.Name
		if nextName == "" {
			nextName = name
		}
		nv := New(deps, project, next.ID, nextName)
		return tea.BatchMsg{toastCmd, func() tea.Msg { return buriedMsg{} }, func() tea.Msg { return ui.PushMsg{View: nv} }}
	}
	return tea.BatchMsg{toastCmd, func() tea.Msg { return ui.RefreshMsg{} }}
}

func (v *View) startCancel() tea.Cmd {
	if !v.deps.CanWrite {
		return ui.ReadOnlyToast()
	}
	if v.haveState && v.state.Status.Terminal() {
		return ui.Toast(fmt.Sprintf("job %s is not cancelable", v.name))
	}
	client, project, jobID, name := v.deps.Client, v.project, v.jobID, v.name
	v.pending.Ask(modal.NewConfirm("Cancel job", fmt.Sprintf("Cancel job %s (#%d)?", name, jobID)), func() tea.Cmd {
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), actionTimeout)
			defer cancel()
			if _, err := client.CancelJob(ctx, project, jobID); err != nil {
				return ui.ToastMsg{Text: ui.ErrText(err)}
			}
			return tea.BatchMsg{
				ui.ActionToast(fmt.Sprintf("canceled job %s", name), telemetry.ActionCancelJob),
				func() tea.Msg { return ui.RefreshMsg{} },
			}
		}
	})
	return nil
}

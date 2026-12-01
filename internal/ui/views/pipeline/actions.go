package pipeline

import (
	"context"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/telemetry"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/form"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/modal"
	"gitlab.com/yagizkambak/glabby/internal/ui/filedialog"
)

func eligibilityFallback(j model.Job) bool {
	return !j.Retryable && !j.Cancelable && !j.Playable
}

func jobRetryable(j model.Job) bool {
	if j.Retryable {
		return true
	}
	if eligibilityFallback(j) {
		return j.Status == model.StatusFailed || j.Status == model.StatusCanceled || j.Status == model.StatusSuccess
	}
	return false
}

func jobCancelable(j model.Job) bool {
	if j.Cancelable {
		return true
	}
	if eligibilityFallback(j) {
		return !j.Status.Terminal() && j.Status != model.StatusManual
	}
	return false
}

func jobPlayable(j model.Job) bool {
	if j.Playable {
		return true
	}
	if eligibilityFallback(j) {
		return j.Status == model.StatusManual
	}
	return false
}

func pipelineNum(p model.Pipeline, fallbackIID int) int {
	if p.IID > 0 {
		return p.IID
	}
	if fallbackIID > 0 {
		return fallbackIID
	}
	return p.ID
}

// idCall performs one write on the job or pipeline with the given id.
type idCall func(ctx context.Context, id int) error

func (v *View) confirmKey(m tea.KeyMsg) tea.Cmd { return v.pending.Key(m) }

func (v *View) playFormKey(m tea.KeyMsg) tea.Cmd {
	submitted, canceled := v.playForm.Update(m)
	if canceled {
		v.playForm = nil
		return nil
	}
	if !submitted {
		return nil
	}
	_, vars, err := v.playForm.Values()
	if err != nil {
		return nil
	}
	v.playForm = nil
	return v.submitPlay(v.playJob, vars)
}

// submitPlay plays j at once, or after a confirmation when the job asks for one.
func (v *View) submitPlay(j model.Job, vars []model.Variable) tea.Cmd {
	if j.ManualConfirm == "" {
		return v.runPlayJob(j, vars)
	}
	body := fmt.Sprintf("Play job %s?", j.Name)
	if len(vars) > 0 {
		body = fmt.Sprintf("Play job %s with %d variable(s)?", j.Name, len(vars))
	}
	c := modal.NewConfirm("Confirm play", body)
	c.Warning = j.ManualConfirm
	c.ConfirmLabel = "Play"
	v.pending.Ask(c, func() tea.Cmd { return v.runPlayJob(j, vars) })
	return nil
}

func (v *View) runPlayJob(j model.Job, vars []model.Variable) tea.Cmd {
	project, client := v.project, v.deps.Client
	copied := append([]model.Variable(nil), vars...)
	return ui.WriteAction(telemetry.ActionPlayJob, fmt.Sprintf("played job %s", j.Name), func(ctx context.Context) error {
		_, err := client.PlayJob(ctx, project, j.ID, copied)
		return err
	})
}

// selectedJob returns the selected non-bridge job, or the toast to show.
func (v *View) selectedJob(prompt string) (model.Job, tea.Cmd) {
	if !v.deps.CanWrite {
		return model.Job{}, ui.ReadOnlyToast()
	}
	c, ok := v.current()
	if !ok || c.kind != kindJob || c.job.Bridge {
		return model.Job{}, ui.Toast(prompt)
	}
	return c.job, nil
}

// openDownload opens the artifact dialog for the selected job cell. It is a
// read, so a read-only token may use it; a bridge is passed on so the dialog
// words the toast. Pipeline cells have none of their own.
func (v *View) openDownload() tea.Cmd {
	c, ok := v.current()
	if !ok || c.kind != kindJob {
		return v.noJobDownload(ok)
	}
	return v.dl.Open(v.deps, filedialog.Artifacts(v.deps, filedialog.Target{
		Project: v.project, JobName: c.job.Name, JobID: c.job.ID, Status: c.job.Status, Bridge: c.job.Bridge,
	}))
}

// noJobDownload handles `d` on a cell without a job (ok: a cell exists, else
// the graph is still loading). A running download still gets its cancel
// question; otherwise a loading graph does nothing and a pipeline cell toasts.
func (v *View) noJobDownload(ok bool) tea.Cmd {
	switch {
	case filedialog.Busy(v.deps):
		return v.dl.Open(v.deps, filedialog.Artifacts(v.deps, filedialog.Target{Project: v.project}))
	case ok:
		return ui.Toast("no artifacts")
	}
	return nil
}

// startJobAction asks for confirmation, then runs call on the selected job.
// verb is "retry" or "cancel"; done is the past tense for the success toast.
func (v *View) startJobAction(verb, done, action string, eligible func(model.Job) bool, call idCall) tea.Cmd {
	j, cmd := v.selectedJob("select a job to " + verb)
	if cmd != nil {
		return cmd
	}
	if !eligible(j) {
		return ui.Toast(fmt.Sprintf("job %s is not %sable", j.Name, verb))
	}
	title := strings.ToUpper(verb[:1]) + verb[1:]
	v.pending.Ask(modal.NewConfirm(title+" job", fmt.Sprintf("%s job %s?", title, j.Name)), func() tea.Cmd {
		return ui.WriteAction(action, fmt.Sprintf("%s job %s", done, j.Name), func(ctx context.Context) error {
			return call(ctx, j.ID)
		})
	})
	return nil
}

func (v *View) startRetryJob() tea.Cmd {
	project, client := v.project, v.deps.Client
	return v.startJobAction("retry", "retried", telemetry.ActionRetryJob, jobRetryable, func(ctx context.Context, id int) error {
		_, err := client.RetryJob(ctx, project, id)
		return err
	})
}

func (v *View) startCancelJob() tea.Cmd {
	project, client := v.project, v.deps.Client
	return v.startJobAction("cancel", "canceled", telemetry.ActionCancelJob, jobCancelable, func(ctx context.Context, id int) error {
		_, err := client.CancelJob(ctx, project, id)
		return err
	})
}

func (v *View) startPlayJob() tea.Cmd {
	j, cmd := v.selectedJob("select a manual job to play")
	if cmd != nil {
		return cmd
	}
	if !jobPlayable(j) {
		return ui.Toast(fmt.Sprintf("job %s is not playable", j.Name))
	}
	f := form.New("Play job "+j.Name, nil, true)
	f.SubmitLabel = "Play"
	f.Warning = j.ManualConfirm
	v.playForm = f
	v.playJob = j
	return nil
}

// startPipelineAction asks for confirmation, then runs call on the pipeline.
// A non-nil refuse returns true for pipelines the action does not apply to.
func (v *View) startPipelineAction(verb, done, action string, refuse func(model.Pipeline) bool, call idCall) tea.Cmd {
	if !v.deps.CanWrite {
		return ui.ReadOnlyToast()
	}
	if !v.loaded || v.graph.Pipeline.ID == 0 {
		return nil
	}
	p := v.graph.Pipeline
	num := pipelineNum(p, v.iid)
	if refuse != nil && refuse(p) {
		return ui.Toast(fmt.Sprintf("pipeline #%d is not %sable", num, verb))
	}
	title := strings.ToUpper(verb[:1]) + verb[1:]
	body := fmt.Sprintf("%s pipeline #%d?", title, num)
	if p.Ref != "" {
		body = fmt.Sprintf("%s pipeline #%d (%s)?", title, num, textsafe.Ident(p.Ref))
	}
	v.pending.Ask(modal.NewConfirm(title+" pipeline", body), func() tea.Cmd {
		return ui.WriteAction(action, fmt.Sprintf("%s pipeline #%d", done, num), func(ctx context.Context) error {
			return call(ctx, p.ID)
		})
	})
	return nil
}

func (v *View) startRetryPipeline() tea.Cmd {
	project, client := v.project, v.deps.Client
	return v.startPipelineAction("retry", "retried", telemetry.ActionRetryPipeline, nil, func(ctx context.Context, id int) error {
		_, err := client.RetryPipeline(ctx, project, id)
		return err
	})
}

func (v *View) startCancelPipeline() tea.Cmd {
	project, client := v.project, v.deps.Client
	terminal := func(p model.Pipeline) bool { return p.Status.Terminal() }
	return v.startPipelineAction("cancel", "canceled", telemetry.ActionCancelPipeline, terminal, func(ctx context.Context, id int) error {
		_, err := client.CancelPipeline(ctx, project, id)
		return err
	})
}

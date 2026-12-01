package pipeline

import (
	"context"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"gitlab.com/yagizkambak/glabby/internal/gitlab/gitlabtest"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/poller"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

// wantAll fails unless out contains every substring.
func wantAll(t *testing.T, out string, subs ...string) {
	t.Helper()
	for _, s := range subs {
		if !strings.Contains(out, s) {
			t.Fatalf("missing %q in:\n%s", s, out)
		}
	}
}

// wantNone fails when out contains any of the substrings.
func wantNone(t *testing.T, out string, subs ...string) {
	t.Helper()
	for _, s := range subs {
		if strings.Contains(out, s) {
			t.Fatalf("unexpected %q in:\n%s", s, out)
		}
	}
}

func containsAll(s string, subs []string) bool {
	for _, sub := range subs {
		if !strings.Contains(s, sub) {
			return false
		}
	}
	return true
}

// hasLine reports whether one line of out contains every substring.
func hasLine(out string, subs ...string) bool {
	return slices.ContainsFunc(strings.Split(out, "\n"), func(l string) bool { return containsAll(l, subs) })
}

// wantToast fails unless msgs is exactly one toast with the given text.
func wantToast(t *testing.T, msgs []tea.Msg, text string) {
	t.Helper()
	if len(msgs) != 1 || msgs[0] != (ui.ToastMsg{Text: text}) {
		t.Fatalf("want toast %q, got %#v", text, msgs)
	}
}

// wantRefused fails unless the key opened no dialog and produced one toast.
func wantRefused(t *testing.T, v *View, msgs []tea.Msg, text string) {
	t.Helper()
	if v.CapturingInput() {
		t.Fatalf("a dialog opened, want a refusal toast %q", text)
	}
	wantToast(t, msgs, text)
}

// wantOpened fails unless the key left a dialog open and produced no messages.
func wantOpened(t *testing.T, v *View, msgs []tea.Msg) {
	t.Helper()
	if !v.CapturingInput() || len(msgs) != 0 {
		t.Fatalf("want an open dialog and no messages: capturing=%v msgs=%#v", v.CapturingInput(), msgs)
	}
}

// wantSubs fails unless the view subscribes to exactly keys, in order.
func wantSubs(t *testing.T, v *View, keys ...poller.Key) {
	t.Helper()
	var got []poller.Key
	for _, j := range v.Subscriptions() {
		got = append(got, j.Key)
	}
	if !slices.Equal(got, keys) {
		t.Fatalf("subscriptions = %v, want %v", got, keys)
	}
}

// feed delivers msg to the view.
func feed(v *View, msg tea.Msg) *View {
	nv, _ := v.Update(msg)
	return nv.(*View)
}

// fetchOnce runs a subscription's fetch and checks whether it reports done.
func fetchOnce(t *testing.T, j poller.Job, wantDone bool) tea.Msg {
	t.Helper()
	msg, done, err := j.Fetch(context.Background())
	if err != nil || done != wantDone {
		t.Fatalf("fetch: done=%v (want %v) err=%v", done, wantDone, err)
	}
	return msg
}

// viewWith builds a loaded view on fake. canWrite selects the token scope.
func viewWith(fake *gitlabtest.Fake, canWrite bool, g model.PipelineGraph) *View {
	d := newDeps()
	d.Client = fake
	d.CanWrite = canWrite
	v := New(d, "g/p", 42).(*View)
	return feed(v, LoadedMsg{Key: v.key(), Graph: g})
}

// screen is the plain text of the view at 120x34.
func screen(v *View) string { return uitest.Strip(v.View(120, 34)) }

// writeLog records the ids the fake client was asked to act on.
type writeLog struct{ retriedJobs, canceledJobs, retriedPipes, canceledPipes []int }

func (w *writeLog) fake() *gitlabtest.Fake {
	return &gitlabtest.Fake{
		RetryJobFn: func(_ context.Context, _ string, id int) (model.JobState, error) {
			w.retriedJobs = append(w.retriedJobs, id)
			return model.JobState{ID: id + 100, Name: "compile", Status: model.StatusPending}, nil
		},
		CancelJobFn: func(_ context.Context, _ string, id int) (model.JobState, error) {
			w.canceledJobs = append(w.canceledJobs, id)
			return model.JobState{ID: id, Name: "unit", Status: model.StatusCanceled}, nil
		},
		RetryPipelineFn: func(_ context.Context, _ string, id int) (model.Pipeline, error) {
			w.retriedPipes = append(w.retriedPipes, id)
			return model.Pipeline{ID: id, IID: 42, Status: model.StatusPending}, nil
		},
		CancelPipelineFn: func(_ context.Context, _ string, id int) (model.Pipeline, error) {
			w.canceledPipes = append(w.canceledPipes, id)
			return model.Pipeline{ID: id, IID: 42, Status: model.StatusCanceled}, nil
		},
	}
}

// confirmAction presses openKey, expects a confirm dialog, answers y and
// returns the messages the confirmed action produced.
func confirmAction(t *testing.T, v *View, openKey string) (*View, []tea.Msg) {
	t.Helper()
	v, msgs := runAll(v, uitest.Key(openKey))
	wantOpened(t, v, msgs)
	v, msgs = runAll(v, uitest.Key("y"))
	if v.CapturingInput() {
		t.Fatalf("dialog still open after y")
	}
	return v, msgs
}

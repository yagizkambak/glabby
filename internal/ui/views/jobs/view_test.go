package jobs

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/gitlab/gitlabtest"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/poller"
	"gitlab.com/yagizkambak/glabby/internal/telemetry"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest/viewtest"
)

var fixedNow = time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

func job(id int, name string, st model.Status, ref string) model.ProjectJob {
	return model.ProjectJob{
		Job: model.Job{
			ID: id, Name: name, Status: st, Stage: "test", Runner: "Docker Desktop Runner",
			Duration: 32 * time.Second, QueuedDuration: 3 * time.Second,
		},
		PipelineIID: 97, Ref: ref, CreatedAt: fixedNow.Add(-10 * time.Minute),
	}
}

func fixtures() []model.ProjectJob {
	lint := job(10, "lint", model.StatusFailed, "refs/merge-requests/38/head")
	lint.FailureReason = "runner_system_failure"
	lint.FailureMessage = "There has been a runner system failure, please try again"
	sonar := job(9, "sonarqube", model.StatusFailed, "main")
	sonar.AllowFailure, sonar.Retryable = true, true
	run := job(8, "build", model.StatusRunning, "main")
	run.StartedAt = fixedNow.Add(-83 * time.Second)
	run.Cancelable = true
	pend := job(7, "deploy", model.StatusPending, "main")
	man := job(6, "release", model.StatusManual, "main")
	man.Playable = true
	ok1 := job(5, "lint", model.StatusSuccess, "refs/merge-requests/38/head")
	ok2 := job(4, "lint", model.StatusSuccess, "refs/merge-requests/38/head")
	return []model.ProjectJob{lint, sonar, run, pend, man, ok1, ok2}
}

func deps(fc *gitlabtest.Fake, write bool) ui.Deps {
	return ui.Deps{Client: fc, Context: config.Context{Name: "t", Host: "gitlab.com"}, Project: "g/p", CanWrite: write}
}

func newTestView(fc *gitlabtest.Fake, write bool) *View {
	return newView(deps(fc, write), func() time.Time { return fixedNow })
}

func loaded(v *View, items []model.ProjectJob) *View {
	nv, _ := v.Update(LoadedMsg{Key: v.Subscriptions()[0].Key, Items: items})
	return nv.(*View)
}

func key(v *View, s string) *View {
	nv, _ := v.Update(uitest.Key(s))
	return nv.(*View)
}

func TestJobsOpensOnFailedTab(t *testing.T) {
	v := loaded(newTestView(&gitlabtest.Fake{}, false), fixtures())
	out := uitest.Strip(v.View(118, 23))
	if !strings.Contains(out, "failed 2") || !strings.Contains(out, "all 7") {
		t.Fatalf("tab counts missing:\n%s", out)
	}
	if !strings.Contains(out, "lint") || !strings.Contains(out, "sonarqube") {
		t.Fatalf("failed jobs not listed:\n%s", out)
	}
	if strings.Contains(out, "release") || strings.Contains(out, "deploy") {
		t.Fatalf("non-failed jobs leaked into the failed tab:\n%s", out)
	}
	if got := len(v.visible()); got != 2 {
		t.Fatalf("visible = %d, want 2", got)
	}
}

func TestJobsTabsSwitch(t *testing.T) {
	v := loaded(newTestView(&gitlabtest.Fake{}, false), fixtures())
	want := map[string]int{"1": 2, "2": 1, "3": 1, "4": 1, "5": 7}
	for k, n := range want {
		v = key(v, k)
		if got := len(v.visible()); got != n {
			t.Fatalf("tab %s: %d rows, want %d", k, got, n)
		}
	}
	v = key(v, "3")
	if out := uitest.Strip(v.View(118, 23)); !strings.Contains(out, "deploy") || strings.Contains(out, "sonarqube") {
		t.Fatalf("pending tab wrong:\n%s", out)
	}
}

func TestJobsAllowFailureMarked(t *testing.T) {
	v := loaded(newTestView(&gitlabtest.Fake{}, false), fixtures())
	out := v.View(118, 23)
	plain := uitest.Strip(out)
	if !strings.Contains(plain, "○ failed*") || !strings.Contains(plain, "allowed failure") {
		t.Fatalf("allow_failure job not marked:\n%s", plain)
	}
	pending := theme.StatusStyle(model.StatusPending).Render("○ failed*")
	if !strings.Contains(out, pending) {
		t.Fatalf("failed* is not drawn in Pending style")
	}
	if strings.Contains(plain, "✕ failed*") {
		t.Fatalf("allowed failure drawn with the failed icon")
	}
}

func TestJobsHistoryFromLoadedRows(t *testing.T) {
	fc := &gitlabtest.Fake{}
	v := loaded(newTestView(fc, false), fixtures())
	// lint (selected, failed) has two earlier successful runs on the same ref.
	out := uitest.Strip(v.View(118, 23))
	if !strings.Contains(out, "history ✓ ✓ ✕") {
		t.Fatalf("history missing:\n%s", out)
	}
	if !strings.Contains(out, "failure There has been a runner system failure") {
		t.Fatalf("failure message missing:\n%s", out)
	}
	// sonarqube has a single run: no history.
	v = key(v, "j")
	if out := uitest.Strip(v.View(118, 23)); !strings.Contains(out, "history —") {
		t.Fatalf("single run should show a dash:\n%s", out)
	}
	if calls := fc.CallNames(); len(calls) != 0 {
		t.Fatalf("history made API calls: %v", calls)
	}
}

func TestJobsEnterOpensLog(t *testing.T) {
	v := loaded(newTestView(&gitlabtest.Fake{}, false), fixtures())
	_, cmd := v.Update(uitest.Key("enter"))
	if cmd == nil {
		t.Fatal("enter returned no command")
	}
	push, ok := cmd().(ui.PushMsg)
	if !ok {
		t.Fatalf("enter returned %#v, want PushMsg", cmd())
	}
	if got := push.View.Title(); got != "lint › log" {
		t.Fatalf("pushed title = %q", got)
	}
}

func TestJobsGOpensGraph(t *testing.T) {
	items := fixtures()
	items[0].PipelineIID = 77
	v := loaded(newTestView(&gitlabtest.Fake{}, false), items)
	_, cmd := v.Update(uitest.Key("g"))
	if cmd == nil {
		t.Fatal("g returned no command")
	}
	push, ok := cmd().(ui.PushMsg)
	if !ok {
		t.Fatalf("g returned %#v, want PushMsg", cmd())
	}
	if got := push.View.Title(); got != "#77" {
		t.Fatalf("pushed title = %q, want #77", got)
	}
}

func TestJobsWidths(t *testing.T) {
	t.Cleanup(func() { _ = theme.Apply("") })
	uitest.ForWidths(t, []int{80, 118, 200}, func(t *testing.T, w int) {
		_ = theme.Apply("")
		v := loaded(newTestView(&gitlabtest.Fake{}, true), fixtures())
		uitest.Golden(t, fmt.Sprintf("testdata/jobs_%d.golden", w), uitest.Strip(v.View(w, 23)))
		for _, tabKey := range []string{"1", "2", "3", "4", "5"} {
			v = key(v, tabKey)
			out := v.View(w, 23)
			if n := len(strings.Split(out, "\n")); n != 23 {
				t.Fatalf("tab %s: %d lines, want 23", tabKey, n)
			}
			uitest.AssertFits(t, out, w, 23)
		}
		uitest.AssertFits(t, v.View(w, 5), w, 5)
		// Another theme must not change the geometry.
		if err := theme.Apply("tech-innovation"); err != nil {
			t.Fatal(err)
		}
		uitest.AssertFits(t, v.View(w, 23), w, 23)
	})
}

func TestJobsReadOnlyBlocksActions(t *testing.T) {
	fc := &gitlabtest.Fake{}
	v := loaded(newTestView(fc, false), fixtures())
	for _, k := range []string{"r", "c", "p"} {
		nv, cmd := v.Update(uitest.Key(k))
		v = nv.(*View)
		if v.CapturingInput() {
			t.Fatalf("%q opened a modal in read-only mode", k)
		}
		msgs := uitest.Msgs(cmd)
		if len(msgs) != 1 || msgs[0] != (ui.ToastMsg{Text: "read-only token (needs api scope)"}) {
			t.Fatalf("%q in read-only mode got %#v", k, msgs)
		}
	}
	if calls := fc.CallNames(); len(calls) != 0 {
		t.Fatalf("read-only mode called %v", calls)
	}
	for _, h := range v.Hints() {
		if (h.Key == "r" || h.Key == "c" || h.Key == "p") && !h.Disabled {
			t.Fatalf("hint %q should be disabled", h.Key)
		}
	}
}

func TestJobsRetryConfirm(t *testing.T) {
	var retried []int
	fc := &gitlabtest.Fake{RetryJobFn: func(_ context.Context, _ string, id int) (model.JobState, error) {
		retried = append(retried, id)
		return model.JobState{ID: id + 100}, nil
	}}
	items := fixtures()
	items[0].Retryable = true
	v := loaded(newTestView(fc, true), items)
	v = key(v, "r")
	if !v.CapturingInput() {
		t.Fatal("r did not open the confirm modal")
	}
	if len(retried) != 0 {
		t.Fatal("retry ran before confirmation")
	}
	nv, cmd := v.Update(uitest.Key("enter"))
	v = nv.(*View)
	msgs := uitest.Msgs(cmd)
	if len(retried) != 1 || retried[0] != 10 {
		t.Fatalf("retried = %v, want [10]", retried)
	}
	var sawToast, sawRefresh bool
	for _, m := range msgs {
		switch m.(type) {
		case ui.ToastMsg:
			sawToast = true
		case ui.RefreshMsg:
			sawRefresh = true
		}
	}
	if !sawToast || !sawRefresh {
		t.Fatalf("msgs = %#v", msgs)
	}
	wantAction(t, msgs, telemetry.ActionRetryJob)
	// Not retryable: toast, no modal.
	v = key(v, "j")
	_, cmd = v.Update(uitest.Key("c"))
	if m := uitest.Msgs(cmd); len(m) != 1 {
		t.Fatalf("non-cancelable job gave %#v", m)
	}
}

func TestJobsSubscriptionAndStaleResults(t *testing.T) {
	fc := &gitlabtest.Fake{ListProjectJobsFn: func(_ context.Context, p string, st []model.Status, limit int) ([]model.ProjectJob, error) {
		if p != "g/p" || len(st) != 0 || limit != 100 {
			return nil, fmt.Errorf("unexpected args %q %v %d", p, st, limit)
		}
		return fixtures(), nil
	}}
	v := newTestView(fc, false)
	subs := v.Subscriptions()
	if len(subs) != 1 || subs[0].Interval < 10*time.Second {
		t.Fatalf("subscriptions = %+v", subs)
	}
	msg, _, err := subs[0].Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	nv, _ := v.Update(msg)
	v = nv.(*View)
	if len(v.items) != 7 {
		t.Fatalf("items = %d", len(v.items))
	}
	nv, _ = v.Update(LoadedMsg{Key: "jobs:other:100", Items: nil})
	if len(nv.(*View).items) != 7 {
		t.Fatal("stale result replaced the list")
	}
}

func TestJobsSummaryAndRunningDuration(t *testing.T) {
	now := fixedNow
	v := newView(deps(&gitlabtest.Fake{}, false), func() time.Time { return now })
	v = loaded(v, fixtures())
	if got := uitest.Strip(v.Summary(80)); got != "last 7 jobs   ✕ 2  ◐ 1  ○ 1" {
		t.Fatalf("summary = %q", got)
	}
	v = key(v, "2")
	if out := uitest.Strip(v.View(118, 23)); !strings.Contains(out, "1:23") || !strings.Contains(out, "running on") {
		t.Fatalf("running job missing live duration:\n%s", out)
	}
	now = now.Add(10 * time.Second)
	if out := uitest.Strip(v.View(118, 23)); !strings.Contains(out, "1:33") || strings.Contains(out, "1:23") {
		t.Fatalf("duration did not advance without a reload:\n%s", out)
	}
}

func TestJobsSearchAndEsc(t *testing.T) {
	v := loaded(newTestView(&gitlabtest.Fake{}, false), fixtures())
	v = key(v, "5")
	v = key(v, "/")
	if !v.CapturingInput() {
		t.Fatal("search did not capture input")
	}
	for _, r := range "deploy" {
		v = key(v, string(r))
	}
	v = key(v, "enter")
	if got := len(v.visible()); got != 1 {
		t.Fatalf("search matched %d rows", got)
	}
	v = key(v, "esc")
	if got := len(v.visible()); got != 7 {
		t.Fatalf("esc left %d rows", got)
	}
}

func TestModule(t *testing.T) {
	m := Module()
	if m.Name != "jobs" || m.Alias != "j" || !m.NeedsProject {
		t.Fatalf("module = %+v", m)
	}
}

func TestJobsHistoryCapAndSelectedLast(t *testing.T) {
	var items []model.ProjectJob
	for id := 20; id >= 11; id-- { // newest first, like the API
		st := model.StatusSuccess
		if id == 15 {
			st = model.StatusFailed
		}
		items = append(items, job(id, "lint", st, "main"))
	}
	v := loaded(newTestView(&gitlabtest.Fake{}, false), items)
	v = key(v, "5")
	v = key(v, "j")
	v = key(v, "j")
	v = key(v, "j")
	v = key(v, "j")
	v = key(v, "j") // id 15, the failed run
	if j, _ := v.selected(); j.ID != 15 {
		t.Fatalf("selected %d", j.ID)
	}
	out := uitest.Strip(v.View(118, 23))
	if !strings.Contains(out, "history ✓ ✓ ✓ ✓ ✕") {
		t.Fatalf("history must end on the selected run, capped at 5:\n%s", out)
	}
}

func TestJobsManualConfirmWarning(t *testing.T) {
	var played []int
	fc := &gitlabtest.Fake{PlayJobFn: func(_ context.Context, _ string, id int, _ []model.Variable) (model.JobState, error) {
		played = append(played, id)
		return model.JobState{}, nil
	}}
	items := fixtures()
	items[4].ManualConfirm = "Deploy to production?"
	v := loaded(newTestView(fc, true), items)
	v = key(v, "4")
	v = key(v, "p")
	if v.playForm == nil || v.playForm.Warning != "Deploy to production?" {
		t.Fatalf("form warning missing")
	}
	nv, cmd := v.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	v = nv.(*View)
	if cmd != nil || !v.pending.Active() {
		t.Fatal("confirm modal expected after submitting a play form with a warning")
	}
	if len(played) != 0 {
		t.Fatal("played before confirmation")
	}
	if out := uitest.Strip(v.View(100, 23)); !strings.Contains(out, "Deploy to production?") {
		t.Fatalf("warning not rendered:\n%s", out)
	}
	_, cmd = v.Update(uitest.Key("enter"))
	msgs := uitest.Msgs(cmd)
	if len(played) != 1 || played[0] != 6 {
		t.Fatalf("played = %v", played)
	}
	wantAction(t, msgs, telemetry.ActionPlayJob)
}

func TestJobsLongQueryFits(t *testing.T) {
	v := loaded(newTestView(&gitlabtest.Fake{}, false), fixtures())
	v.search.Set(strings.Repeat("x", 300))
	for _, tb := range []string{"1", "5"} {
		v = key(v, tb)
		uitest.AssertFits(t, v.View(80, 23), 80, 23)
	}
}

func TestJobsLoadErrorRenders(t *testing.T) {
	v := newTestView(&gitlabtest.Fake{}, false)
	v.Subscriptions()
	nv, _ := v.Update(poller.ErrMsg{Key: v.key(), Err: fmt.Errorf("boom")})
	out := uitest.Strip(nv.(*View).View(118, 23))
	if !strings.Contains(out, "could not load jobs: boom") || strings.Contains(out, "loading…") {
		t.Fatalf("missing error line:\n%s", out)
	}
}

func TestJobsNarrowWidths(t *testing.T) {
	loadedView := loaded(newTestView(&gitlabtest.Fake{}, false), fixtures())
	unloadedView := newTestView(&gitlabtest.Fake{}, false)

	uitest.ForWidths(t, []int{1, 2, 3}, func(t *testing.T, w int) {
		for _, h := range []int{3, 20} {
			uitest.AssertFits(t, loadedView.View(w, h), w, h)
			uitest.AssertFits(t, unloadedView.View(w, h), w, h)
		}
	})
}

// An empty tab has no job to detail: no box with an empty title and blank rows.
func TestJobsEmptyTabDrawsNoDetailBox(t *testing.T) {
	v := loaded(newTestView(&gitlabtest.Fake{}, false), nil)
	out := uitest.Strip(v.View(80, 24))
	if strings.ContainsAny(out, "┌└│") {
		t.Fatalf("empty detail box:\n%s", out)
	}
	uitest.AssertFits(t, v.View(80, 24), 80, 24)
	v = loaded(newTestView(&gitlabtest.Fake{}, false), []model.ProjectJob{{ID: 1, Name: "unit", Status: model.StatusFailed}})
	if out := uitest.Strip(v.View(80, 24)); !strings.Contains(out, "┌─ unit") {
		t.Fatalf("the box of a selected job is gone:\n%s", out)
	}
}

func wantAction(t *testing.T, msgs []tea.Msg, action string) {
	t.Helper()
	if got := viewtest.ToastActions(msgs); !slices.Equal(got, []string{action}) {
		t.Fatalf("toast actions = %v, want [%s]", got, action)
	}
}

func TestJobsCancelConfirmCountsAction(t *testing.T) {
	var canceled []int
	fc := &gitlabtest.Fake{CancelJobFn: func(_ context.Context, _ string, id int) (model.JobState, error) {
		canceled = append(canceled, id)
		return model.JobState{ID: id}, nil
	}}
	items := fixtures()
	items[0].Cancelable = true
	v := key(loaded(newTestView(fc, true), items), "c")
	_, cmd := v.Update(uitest.Key("enter"))
	msgs := uitest.Msgs(cmd)
	if len(canceled) != 1 {
		t.Fatalf("canceled = %v", canceled)
	}
	wantAction(t, msgs, telemetry.ActionCancelJob)
}

package runners

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/gitlab/gitlabtest"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/telemetry"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/listview"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/table"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest/viewtest"
)

var fixedNow = time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

func fixtures() []model.Runner {
	return []model.Runner{
		{
			ID: 101, Description: "shared-docker-01", Type: "group_type", Status: "online", Busy: true,
			Tags: []string{"docker", "linux", "amd64"}, Version: "19.0.1", Executor: "docker", Platform: "linux/amd64",
			ContactedAt: fixedNow.Add(-12 * time.Second),
		},
		{
			ID: 102, Description: "idle-runner", Type: "project_type", Status: "online",
			Tags: []string{"docker"}, Version: "18.6.0", ContactedAt: fixedNow.Add(-5 * time.Minute),
		},
		{
			ID: 103, Description: "paused-runner", Type: "project_type", Status: "online", Paused: true,
			Version: "19.0.1", ContactedAt: fixedNow.Add(-30 * time.Second),
		},
		{
			ID: 104, Description: "an-offline-runner-with-a-long-description", Type: "group_type", Status: "offline",
			Tags: []string{"gpu", "cuda", "very-long-tag-name"}, Version: "19.0.1", ContactedAt: fixedNow.Add(-3 * time.Hour),
		},
	}
}

func runnerJobs() []model.ProjectJob {
	return []model.ProjectJob{
		{
			Job:         model.Job{ID: 9, Name: "unit", Status: model.StatusRunning, StartedAt: fixedNow.Add(-83 * time.Second)},
			PipelineIID: 42, Ref: "refs/merge-requests/7/head",
		},
		{
			Job:         model.Job{ID: 8, Name: "lint", Status: model.StatusSuccess, Duration: time.Minute, StartedAt: fixedNow.Add(-time.Hour)},
			PipelineIID: 41, Ref: "main",
		},
	}
}

func newTestViewWith(f *gitlabtest.Fake, canWrite bool) *View {
	d := ui.Deps{Client: f, Context: config.Context{Name: "t", Host: "gitlab.com"}, Project: "g/p", CanWrite: canWrite}
	v := newView(d, func() time.Time { return fixedNow })
	// Fire the debounce timer at once; tests never sleep.
	v.after = func(_ time.Duration, fn func(time.Time) tea.Msg) tea.Cmd {
		return func() tea.Msg { return fn(fixedNow) }
	}
	return v
}

func newTestView() *View { return newTestViewWith(&gitlabtest.Fake{}, true) }

func loaded(v *View, items []model.Runner) *View {
	nv, _ := v.Update(loadedMsg{Key: v.Subscriptions()[0].Key, Items: items})
	return nv.(*View)
}

func key(v *View, s string) (*View, tea.Cmd) {
	nv, cmd := v.Update(uitest.Key(s))
	return nv.(*View), cmd
}

// run executes cmd and feeds its message back into v, following the commands
// that come out of it. Batch members are executed and collected, not fed back.
func run(v *View, cmd tea.Cmd) (*View, []tea.Msg) {
	var out []tea.Msg
	queue := []tea.Cmd{cmd}
	for len(queue) > 0 {
		c := queue[0]
		queue = queue[1:]
		if c == nil {
			continue
		}
		msg := c()
		if b, ok := msg.(tea.BatchMsg); ok {
			for _, bc := range b {
				out = append(out, bc())
			}
			continue
		}
		out = append(out, msg)
		nv, next := v.Update(msg)
		v = nv.(*View)
		queue = append(queue, next)
	}
	return v, out
}

func setProfile(t *testing.T) {
	t.Helper()
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev); _ = theme.Apply("") })
}

func TestModule(t *testing.T) {
	m := Module()
	if m.Name != "runners" || m.Alias != "rn" || !m.NeedsProject || m.New == nil {
		t.Fatalf("%+v", m)
	}
}

func TestRunnersStatusCells(t *testing.T) {
	setProfile(t)
	v := loaded(newTestView(), fixtures())
	v.frame = 0
	cases := []struct {
		r    model.Runner
		want string
		st   lipgloss.Style
	}{
		{fixtures()[0], "◐ busy", theme.StatusStyle(model.StatusRunning)},
		{fixtures()[1], "● idle", theme.OK},
		{fixtures()[2], "⏸ paused", theme.StatusStyle(model.StatusManual)},
		{fixtures()[3], "○ offline", theme.Dim},
	}
	id := func(s lipgloss.Style) lipgloss.Style { return s }
	for _, c := range cases {
		got := v.statusCell(c.r, id)
		if uitest.Strip(got) != c.want {
			t.Errorf("cell = %q, want %q", uitest.Strip(got), c.want)
		}
		if got != c.st.Render(c.want) {
			t.Errorf("%s: wrong style: %q", c.want, got)
		}
	}
	sum := uitest.Strip(v.Summary(80))
	if want := "4 project/group   ● 2 online  ⏸ 1 paused  ○ 1 offline   + instance runners"; sum != want {
		t.Fatalf("Summary = %q, want %q", sum, want)
	}
}

func TestRunnersOldVersionFlag(t *testing.T) {
	setProfile(t)
	v := loaded(newTestView(), fixtures())
	newest := newestVersion(v.items)
	if !olderThan("18.6.0", newest) || olderThan("19.0.1", newest) || olderThan("", newest) || olderThan("weird", newest) {
		t.Fatalf("olderThan wrong for newest %v", newest)
	}
	l := table.Compute(columns(), 200-listview.MarkerWidth, colGap)
	old := v.row(fixtures()[1], false, l, newest)
	cur := v.row(fixtures()[0], false, l, newest)
	if !strings.Contains(old, theme.Warn.Render("18.6.0")) {
		t.Errorf("old version not in Pending: %q", old)
	}
	if strings.Contains(cur, theme.Warn.Render("19.0.1")) {
		t.Errorf("newest version flagged: %q", cur)
	}
	for _, c := range []struct{ a, b string }{{"18.10.0", "18.9.0"}, {"v19.0.0-rc1", "18.99.9"}} {
		pa, _ := semver(c.a)
		pb, _ := semver(c.b)
		if compareVersions(pa, pb) <= 0 {
			t.Errorf("%s should be newer than %s", c.a, c.b)
		}
	}
}

func TestRunnersInstanceFetchedOnlyOnI(t *testing.T) {
	f := &gitlabtest.Fake{
		RunnerJobsFn:           func(context.Context, int, int) ([]model.ProjectJob, error) { return nil, nil },
		CountInstanceRunnersFn: func(context.Context, string) (int, error) { return 7, nil },
	}
	v := loaded(newTestViewWith(f, true), fixtures())
	v, _ = key(v, "j")
	v, _ = key(v, "k")
	if got := f.CallNames(); contains(got, "CountInstanceRunners") {
		t.Fatalf("count fetched without i: %v", got)
	}
	if !strings.Contains(uitest.Strip(v.View(118, 23)), "hidden · i counts them") {
		t.Fatalf("expected hidden hint:\n%s", uitest.Strip(v.View(118, 23)))
	}
	v, cmd := key(v, "i")
	v, _ = run(v, cmd)
	if n := count(f.CallNames(), "CountInstanceRunners"); n != 1 {
		t.Fatalf("count calls = %d", n)
	}
	if out := uitest.Strip(v.View(118, 23)); !strings.Contains(out, "instance runners (gitlab.com shared): 7 online · i hides count") {
		t.Fatalf("shown line missing:\n%s", out)
	}
	if got := uitest.Strip(v.Summary(100)); !strings.Contains(got, "+ 7 instance runners") {
		t.Fatalf("summary = %q", got)
	}
	v, cmd = key(v, "i") // hide
	if cmd != nil {
		t.Fatal("hiding fetched")
	}
	v, cmd = key(v, "i") // show again: cached
	if cmd != nil || count(f.CallNames(), "CountInstanceRunners") != 1 {
		t.Fatalf("refetched: %v", f.CallNames())
	}
	if !strings.Contains(uitest.Strip(v.View(118, 23)), "7 online · i hides count") {
		t.Fatal("cached count not shown")
	}
}

func contains(s []string, x string) bool { return count(s, x) > 0 }

func count(s []string, x string) int {
	n := 0
	for _, e := range s {
		if e == x {
			n++
		}
	}
	return n
}

func pauseFake(pausedID *int, pausedTo *bool) *gitlabtest.Fake {
	return &gitlabtest.Fake{
		RunnerJobsFn: func(context.Context, int, int) ([]model.ProjectJob, error) { return nil, nil },
		SetRunnerPausedFn: func(_ context.Context, id int, p bool) error {
			*pausedID, *pausedTo = id, p
			return nil
		},
	}
}

func TestRunnersPauseConfirm(t *testing.T) {
	var pausedID int
	var pausedTo bool
	f := pauseFake(&pausedID, &pausedTo)
	v := loaded(newTestViewWith(f, true), fixtures())
	v, cmd := key(v, "p")
	if cmd != nil || !v.pending.Active() {
		t.Fatal("p should open a confirm")
	}
	if contains(f.CallNames(), "SetRunnerPaused") {
		t.Fatal("write before confirmation")
	}
	if !strings.Contains(uitest.Strip(v.View(118, 23)), "Pause runner") {
		t.Fatal("modal not rendered")
	}
	v, _ = key(v, "n")
	if v.pending.Active() || contains(f.CallNames(), "SetRunnerPaused") {
		t.Fatal("cancel must not write")
	}
	v, _ = key(v, "p")
	v, cmd = key(v, "y")
	_, msgs := run(v, cmd)
	if pausedID != 101 || !pausedTo {
		t.Fatalf("paused %d to %v", pausedID, pausedTo)
	}
	var toasted, refreshed bool
	for _, m := range msgs {
		switch m := m.(type) {
		case ui.ToastMsg:
			toasted = strings.Contains(m.Text, "paused runner #101")
		case ui.RefreshMsg:
			refreshed = true
		}
	}
	if !toasted || !refreshed {
		t.Fatalf("msgs = %#v", msgs)
	}
	wantAction(t, msgs, telemetry.ActionRunnerAction)
}

func TestRunnersPausedRunnerResumes(t *testing.T) {
	var pausedID int
	var pausedTo bool
	f := pauseFake(&pausedID, &pausedTo)
	v := loaded(newTestViewWith(f, true), fixtures())
	v, _ = key(v, "j")
	v, _ = key(v, "j")
	if !strings.Contains(uitest.Strip(v.View(118, 23)), "p resume") {
		t.Fatal("resume hint missing")
	}
	v, _ = key(v, "p")
	v, cmd := key(v, "y")
	run(v, cmd)
	if pausedID != 103 || pausedTo {
		t.Fatalf("resume sent %d %v", pausedID, pausedTo)
	}
}

// The 403 wording comes from the gitlab layer (see ui.TestEveryWriteErrorIsReadable);
// the view shows the error's user text, and other errors go through ErrText.
func TestRunnersPauseErrors(t *testing.T) {
	tests := []struct {
		name string
		err  error
		key  string
		want string
	}{
		{"403 user text", userTextErr("forbidden: needs maintainer role"), "enter", "forbidden: needs maintainer role"},
		{"other error", errors.New("boom"), "y", "boom"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var id int
			var to bool
			f := pauseFake(&id, &to)
			f.SetRunnerPausedFn = func(context.Context, int, bool) error { return tt.err }
			v := loaded(newTestViewWith(f, true), fixtures())
			v, _ = key(v, "p")
			v, cmd := key(v, tt.key)
			_, msgs := run(v, cmd)
			if len(msgs) != 1 {
				t.Fatalf("msgs = %#v", msgs)
			}
			if tm, ok := msgs[0].(ui.ToastMsg); !ok || tm.Text != tt.want {
				t.Fatalf("msgs = %#v", msgs)
			}
		})
	}
}

func TestRunnersReadOnlyBlocksPause(t *testing.T) {
	f := &gitlabtest.Fake{RunnerJobsFn: func(context.Context, int, int) ([]model.ProjectJob, error) { return nil, nil }}
	v := loaded(newTestViewWith(f, false), fixtures())
	v, cmd := key(v, "p")
	if v.pending.Active() || cmd == nil {
		t.Fatal("read-only p must toast, not confirm")
	}
	if tm := cmd().(ui.ToastMsg); tm.Text != "read-only token (needs api scope)" {
		t.Fatalf("toast = %q", tm.Text)
	}
	if contains(f.CallNames(), "SetRunnerPaused") {
		t.Fatal("write called")
	}
}

func TestRunnersEnterPushesJobs(t *testing.T) {
	f := &gitlabtest.Fake{RunnerJobsFn: func(context.Context, int, int) ([]model.ProjectJob, error) { return runnerJobs(), nil }}
	v := loaded(newTestViewWith(f, true), fixtures())
	v, _ = key(v, "j")
	_, cmd := key(v, "enter")
	if cmd == nil {
		t.Fatal("enter returned no cmd")
	}
	push, ok := cmd().(ui.PushMsg)
	if !ok {
		t.Fatalf("enter did not push: %T", cmd())
	}
	jv := push.View
	if jv.Title() != "runner #102 jobs" || jv.Subscriptions() != nil {
		t.Fatalf("title %q subs %v", jv.Title(), jv.Subscriptions())
	}
	if !strings.Contains(uitest.Strip(jv.View(100, 10)), "loading") {
		t.Fatal("expected loading state")
	}
	msg := jv.Init()()
	jv, _ = jv.Update(msg)
	out := uitest.Strip(jv.View(118, 10))
	for _, want := range []string{"JOB", "unit", "#42", "!7", "lint", "main", "running"} {
		if !strings.Contains(out, want) {
			t.Errorf("jobs view missing %q:\n%s", want, out)
		}
	}
	uitest.ForWidths(t, []int{80, 118, 200}, func(t *testing.T, w int) {
		uitest.AssertFits(t, jv.View(w, 10), w, 10)
	})
	jv, _ = jv.Update(uitest.Key("j"))
	if !strings.Contains(uitest.Strip(jv.View(118, 10)), "▌ ") {
		t.Fatal("no selection marker")
	}
}

func TestRunnersJobsFetchError(t *testing.T) {
	f := &gitlabtest.Fake{RunnerJobsFn: func(context.Context, int, int) ([]model.ProjectJob, error) {
		return nil, errors.New("boom")
	}}
	jv := ui.View(newJobsView(ui.Deps{Client: f}, model.Runner{ID: 7}, time.Now))
	jv, _ = jv.Update(jv.Init()())
	out := uitest.Strip(jv.View(118, 10))
	if !strings.Contains(out, "could not load jobs") || strings.Contains(out, "no jobs on this runner yet") {
		t.Fatalf("failed fetch must show the error, not the empty state:\n%s", out)
	}
}

func TestRunnersJobsFetchedOnSelectionAndCached(t *testing.T) {
	f := &gitlabtest.Fake{RunnerJobsFn: func(_ context.Context, id int, _ int) ([]model.ProjectJob, error) {
		if id == 101 {
			return runnerJobs(), nil
		}
		return nil, nil
	}}
	now := fixedNow
	v := newTestViewWith(f, true)
	v.now = func() time.Time { return now }
	nv, cmd := v.Update(loadedMsg{Key: v.Subscriptions()[0].Key, Items: fixtures()})
	v = nv.(*View)
	v, _ = run(v, cmd)
	if n := count(f.CallNames(), "RunnerJobs"); n != 1 {
		t.Fatalf("initial fetches = %d", n)
	}
	out := uitest.Strip(v.View(118, 23))
	for _, want := range []string{"running unit #42 !7 1:23", "✓"} {
		if !strings.Contains(out, want) {
			t.Errorf("detail missing %q:\n%s", want, out)
		}
	}
	// Staying inside the TTL does not refetch; moving to another runner does, once.
	v, cmd = key(v, "k")
	if cmd != nil {
		t.Fatal("refetched inside TTL")
	}
	v, cmd = key(v, "j")
	v, _ = run(v, cmd)
	v, cmd = key(v, "k")
	if cmd != nil || count(f.CallNames(), "RunnerJobs") != 2 {
		t.Fatalf("calls = %v", f.CallNames())
	}
	// After the TTL the next selection refreshes.
	now = now.Add(31 * time.Second)
	_, cmd = key(v, "g") // runner 101 again, its entry is stale
	if cmd == nil {
		t.Fatal("expected a fetch after the TTL")
	}
	run(v, cmd)
	if n := count(f.CallNames(), "RunnerJobs"); n != 3 {
		t.Fatalf("calls after TTL = %d", n)
	}
}

func TestRunnersDetailIdle(t *testing.T) {
	f := &gitlabtest.Fake{RunnerJobsFn: func(context.Context, int, int) ([]model.ProjectJob, error) { return nil, nil }}
	v := newTestViewWith(f, true)
	nv, cmd := v.Update(loadedMsg{Key: v.Subscriptions()[0].Key, Items: fixtures()})
	v, _ = run(nv.(*View), cmd)
	out := uitest.Strip(v.View(118, 23))
	if !strings.Contains(out, "— idle") || !strings.Contains(out, "executor docker · linux/amd64") {
		t.Fatalf("detail wrong:\n%s", out)
	}
	if !strings.Contains(out, "┌─ #101 shared-docker-01") || !strings.Contains(out, "p pause ─┐") {
		t.Fatalf("title/hint wrong:\n%s", out)
	}
}

func TestRunnersContactedTicks(t *testing.T) {
	now := fixedNow
	v := loaded(newTestView(), fixtures())
	v.now = func() time.Time { return now }
	if !strings.Contains(uitest.Strip(v.View(118, 23)), "12s ago") {
		t.Fatal("12s ago missing")
	}
	now = now.Add(8 * time.Second)
	if !strings.Contains(uitest.Strip(v.View(118, 23)), "20s ago") {
		t.Fatal("contacted did not tick")
	}
}

func TestRunnersContactedAgo(t *testing.T) {
	tests := []struct {
		name string
		at   time.Time
		want string
	}{
		{"minutes", fixedNow.Add(-5 * time.Minute), "5m ago"},
		{"hours", fixedNow.Add(-3 * time.Hour), "3h ago"},
		{"days", fixedNow.Add(-49 * time.Hour), "2d ago"},
		{"never", time.Time{}, "never"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := model.Runner{ID: 1, Description: "r", Status: "online", ContactedAt: tt.at}
			v := loaded(newTestView(), []model.Runner{r})
			if out := uitest.Strip(v.View(118, 23)); !strings.Contains(out, tt.want) {
				t.Errorf("want %q in:\n%s", tt.want, out)
			}
		})
	}
}

func TestRunnersSearchAndStates(t *testing.T) {
	v := loaded(newTestView(), fixtures())
	v, _ = key(v, "/")
	if !v.CapturingInput() {
		t.Fatal("search should capture input")
	}
	for _, r := range "gpu" {
		v, _ = key(v, string(r))
	}
	v, _ = key(v, "enter")
	if got := v.visible(); len(got) != 1 || got[0].ID != 104 {
		t.Fatalf("visible = %v", got)
	}
	v, _ = key(v, "esc")
	if len(v.visible()) != 4 {
		t.Fatal("esc should clear the query")
	}

	empty := loaded(newTestView(), nil)
	if !strings.Contains(uitest.Strip(empty.View(100, 23)), "no project or group runners") {
		t.Fatal("empty state missing")
	}
	fresh := newTestView()
	if !strings.Contains(uitest.Strip(fresh.View(100, 23)), "loading") {
		t.Fatal("loading state missing")
	}
	nv, _ := fresh.Update(ui.TickMsg{Frame: 3})
	if nv.(*View).frame != 3 {
		t.Fatal("tick ignored")
	}
}

func TestRunnersStaleResultsIgnored(t *testing.T) {
	v := loaded(newTestView(), fixtures())
	nv, _ := v.Update(loadedMsg{Key: "runners:other/project", Items: nil})
	if len(nv.(*View).items) != 4 {
		t.Fatal("foreign key replaced items")
	}
	nv, _ = v.Update(countMsg{Project: "other", N: 9})
	if nv.(*View).instanceKnown {
		t.Fatal("foreign count accepted")
	}
}

func buildWithJobs() *View {
	f := &gitlabtest.Fake{RunnerJobsFn: func(context.Context, int, int) ([]model.ProjectJob, error) { return runnerJobs(), nil }}
	v := newTestViewWith(f, true)
	nv, cmd := v.Update(loadedMsg{Key: v.Subscriptions()[0].Key, Items: fixtures()})
	v, _ = run(nv.(*View), cmd)
	return v
}

func TestRunnersWidths(t *testing.T) {
	setProfile(t)
	uitest.ForWidths(t, []int{80, 118, 200}, func(t *testing.T, w int) {
		v := buildWithJobs()
		for _, h := range []int{23, 5, 10} { // normal and short terminals
			uitest.AssertFits(t, v.View(w, h), w, h)
		}
		v, _ = key(v, "p")
		uitest.AssertFits(t, v.View(w, 23), w, 23) // modal overlay
	})
}

func TestRunnersColumnsByWidth(t *testing.T) {
	setProfile(t)
	for _, w := range []int{80, 118, 200} {
		t.Run(fmt.Sprintf("%d", w), func(t *testing.T) {
			header := uitest.Strip(strings.Split(buildWithJobs().View(w, 23), "\n")[1])
			for col, shown := range map[string]bool{"STATUS": true, "DESCRIPTION": true, "JOBS": w >= 118, "CONTACTED": true} {
				if strings.Contains(header, col) != shown {
					t.Errorf("column %s shown=%v want %v\n%s", col, !shown, shown, header)
				}
			}
		})
	}
}

func TestRunnersOtherTheme(t *testing.T) {
	setProfile(t)
	if err := theme.Apply("tech-innovation"); err != nil {
		t.Fatal(err)
	}
	v := buildWithJobs()
	uitest.ForWidths(t, []int{80, 118, 200}, func(t *testing.T, w int) {
		uitest.AssertFits(t, v.View(w, 23), w, 23)
	})
	if got := v.Summary(60); ansi.StringWidth(got) > 60 {
		t.Fatalf("summary too wide: %q", got)
	}
}

func jobsFake() *gitlabtest.Fake {
	return &gitlabtest.Fake{RunnerJobsFn: func(context.Context, int, int) ([]model.ProjectJob, error) { return runnerJobs(), nil }}
}

func TestRunnersStuckLoadingRecovers(t *testing.T) {
	f := jobsFake()
	now := fixedNow
	v := newTestViewWith(f, true)
	v.now = func() time.Time { return now }
	nv, cmd := v.Update(loadedMsg{Key: v.Subscriptions()[0].Key, Items: fixtures()})
	v = nv.(*View)
	if cmd == nil {
		t.Fatal("first load should fetch")
	}
	// The answer goes to another view (after enter), so the entry stays loading.
	if n := count(f.CallNames(), "RunnerJobs"); n != 0 {
		t.Fatalf("calls = %d", n)
	}
	now = now.Add(fetchTimeout / 2)
	if _, cmd = key(v, "g"); cmd != nil {
		t.Fatal("refetched while still in flight")
	}
	now = now.Add(fetchTimeout)
	v, cmd = key(v, "g")
	if cmd == nil {
		t.Fatal("stuck entry never recovers")
	}
	run(v, cmd)
	if n := count(f.CallNames(), "RunnerJobs"); n != 1 {
		t.Fatalf("calls = %d", n)
	}

	// Same for the instance count.
	f.CountInstanceRunnersFn = func(context.Context, string) (int, error) { return 3, nil }
	v, cmd = key(v, "i")
	if cmd == nil {
		t.Fatal("i should count")
	}
	v, _ = key(v, "i")
	if _, cmd = key(v, "i"); cmd != nil {
		t.Fatal("recounted while in flight")
	}
	now = now.Add(2 * fetchTimeout)
	v, _ = key(v, "i")
	if _, cmd = key(v, "i"); cmd == nil {
		t.Fatal("stuck count never recovers")
	}
}

func TestRunnersReloadDoesNotRefetch(t *testing.T) {
	f := jobsFake()
	now := fixedNow
	v := newTestViewWith(f, true)
	v.now = func() time.Time { return now }
	k := v.Subscriptions()[0].Key
	nv, cmd := v.Update(loadedMsg{Key: k, Items: fixtures()})
	v, _ = run(nv.(*View), cmd)
	now = now.Add(31 * time.Second)
	nv, cmd = v.Update(loadedMsg{Key: k, Items: fixtures()})
	if cmd != nil {
		t.Fatal("poll refreshed an expired entry")
	}
	_ = nv
	if n := count(f.CallNames(), "RunnerJobs"); n != 1 {
		t.Fatalf("RunnerJobs calls = %d, want 1", n)
	}
}

func TestRunnersSelectionDebounced(t *testing.T) {
	f := jobsFake()
	var ids []int
	f.RunnerJobsFn = func(_ context.Context, id int, _ int) ([]model.ProjectJob, error) {
		ids = append(ids, id)
		return nil, nil
	}
	v := newTestViewWith(f, true)
	nv, cmd := v.Update(loadedMsg{Key: v.Subscriptions()[0].Key, Items: fixtures()})
	v, _ = run(nv.(*View), cmd)
	ids = nil
	var ticks []tea.Cmd
	for range 3 {
		var c tea.Cmd
		v, c = key(v, "j")
		ticks = append(ticks, c)
	}
	if len(ids) != 0 {
		t.Fatalf("fetched before the timers fired: %v", ids)
	}
	for _, c := range ticks {
		v, _ = run(v, c)
	}
	if len(ids) != 1 || ids[0] != 104 {
		t.Fatalf("fetched %v, want only runner 104", ids)
	}
}

func TestRunnersNarrowSkipsDetail(t *testing.T) {
	v := loaded(newTestView(), fixtures())
	uitest.AssertFits(t, v.View(4, 23), 4, 23)
	if strings.Contains(uitest.Strip(v.View(4, 23)), "┌") {
		t.Fatal("detail box drawn at width 4")
	}
}

func TestRunnersNarrowWidths(t *testing.T) {
	loadedView := loaded(newTestView(), fixtures())
	unloadedView := newTestView()
	jv := newJobsView(ui.Deps{Client: &gitlabtest.Fake{}}, fixtures()[0], func() time.Time { return fixedNow })
	jv.Update(runnerJobsMsg{RunnerID: fixtures()[0].ID, Jobs: runnerJobs()})

	uitest.ForWidths(t, []int{1, 2, 3}, func(t *testing.T, w int) {
		for _, h := range []int{3, 20} {
			uitest.AssertFits(t, loadedView.View(w, h), w, h)
			uitest.AssertFits(t, unloadedView.View(w, h), w, h)
			uitest.AssertFits(t, jv.View(w, h), w, h)
		}
	})
}

type userTextErr string

func (e userTextErr) Error() string    { return "raw: " + string(e) }
func (e userTextErr) UserText() string { return string(e) }

func wantAction(t *testing.T, msgs []tea.Msg, action string) {
	t.Helper()
	if got := viewtest.ToastActions(msgs); !slices.Equal(got, []string{action}) {
		t.Fatalf("toast actions = %v, want [%s]", got, action)
	}
}

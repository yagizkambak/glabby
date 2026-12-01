package pipeline

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/gitlab"
	"gitlab.com/yagizkambak/glabby/internal/gitlab/gitlabtest"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/poller"
	"gitlab.com/yagizkambak/glabby/internal/telemetry"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest/viewtest"
)

// fixtureGraph mirrors internal/gitlab/testdata/graph.json.
func fixtureGraph() model.PipelineGraph {
	down := model.PipelineRef{Project: "g/deploy-infra", ID: 9001, IID: 7, Status: model.StatusRunning, SourceJob: "trigger-deploy"}
	return model.PipelineGraph{
		Pipeline: model.Pipeline{ID: 1042, IID: 42, Status: model.StatusRunning, Ref: "main"},
		Upstream: &model.PipelineRef{Project: "g/umbrella", ID: 5001, IID: 5, Status: model.StatusSuccess},
		Downstream: []model.PipelineRef{
			down,
			{IID: 8, Status: model.StatusFailed, SourceJob: "trigger-secret", Unavailable: true},
		},
		Stages: []model.Stage{
			{Name: "build", Status: model.StatusSuccess, Jobs: []model.Job{
				{ID: 1, Name: "compile", Stage: "build", Status: model.StatusSuccess, Duration: 83 * time.Second},
				{ID: 2, Name: "lint", Stage: "build", Status: model.StatusSuccess, Duration: 20 * time.Second, AllowFailure: true},
			}},
			{Name: "test", Status: model.StatusRunning, Jobs: []model.Job{
				{ID: 3, Name: "unit", Stage: "test", Status: model.StatusRunning, Duration: 12 * time.Second, Needs: []string{"compile"}},
				{ID: 4, Name: "e2e", Stage: "test", Status: model.StatusManual, ManualConfirm: "really run e2e?", Needs: []string{"compile", "lint"}},
			}},
			{Name: "deploy", Status: model.StatusCreated, Jobs: []model.Job{
				{ID: 5, Name: "trigger-deploy", Stage: "deploy", Status: model.StatusRunning, Bridge: true, Downstream: &down},
				{ID: 6, Name: "trigger-secret", Stage: "deploy", Status: model.StatusFailed, Bridge: true, Downstream: &model.PipelineRef{IID: 8, Status: model.StatusFailed, Unavailable: true}},
			}},
		},
	}
}

func newDeps() ui.Deps {
	return ui.Deps{Client: &gitlabtest.Fake{}, Context: config.Context{Name: "t", Host: "gitlab.com"}, Project: "g/p"}
}

var fixedNow = time.Date(2026, 11, 27, 10, 2, 24, 0, time.UTC)

func loadedView(g model.PipelineGraph) *View {
	v := New(newDeps(), "g/p", 42).(*View)
	v.now = func() time.Time { return fixedNow }
	nv, _ := v.Update(LoadedMsg{Key: v.key(), Graph: g})
	return nv.(*View)
}

func press(v *View, keys ...string) *View {
	for _, k := range keys {
		v = feed(v, uitest.Key(k))
	}
	return v
}

func run(v *View, k string) (*View, tea.Msg) {
	nv, cmd := v.Update(uitest.Key(k))
	if cmd == nil {
		return nv.(*View), nil
	}
	return nv.(*View), cmd()
}

func TestGraphRendersStages(t *testing.T) {
	v := loadedView(fixtureGraph())
	uitest.Golden(t, "testdata/stages.golden", uitest.Strip(v.View(120, 34)))
}

func TestGraphNavigation(t *testing.T) {
	v := loadedView(fixtureGraph())
	if c, _ := v.current(); c.job.Name != "compile" {
		t.Fatalf("initial selection = %q, want compile", c.job.Name)
	}
	v = press(v, "j", "l")
	if c, _ := v.current(); c.job.Name != "e2e" {
		t.Fatalf("after j,l = %q, want e2e", c.job.Name)
	}
	v = press(v, "k", "h")
	if c, _ := v.current(); c.job.Name != "compile" {
		t.Fatalf("after k,h = %q, want compile", c.job.Name)
	}
	v = press(v, "h")
	if c, _ := v.current(); c.kind != kindUpstream {
		t.Fatalf("h from first stage should reach upstream, got %v", c.kind)
	}
	v = press(v, "l", "l", "l", "l", "l")
	if c, _ := v.current(); c.kind != kindDownstream {
		t.Fatalf("expected downstream column, got %v", c.kind)
	}
	// "n" keeps the selected job.
	v = loadedView(fixtureGraph())
	v = press(v, "l", "j", "n")
	if c, _ := v.current(); c.job.Name != "e2e" || !v.needs {
		t.Fatalf("needs toggle lost selection: %q needs=%v", c.job.Name, v.needs)
	}
	if out := uitest.Strip(v.View(120, 30)); !strings.Contains(out, "layer 3") {
		t.Fatalf("needs view should render layers:\n%s", out)
	}
}

func TestGraphEnterDownstreamPushesGraph(t *testing.T) {
	v := loadedView(fixtureGraph())
	v = press(v, "l", "l") // deploy stage, trigger-deploy
	_, msg := run(v, "enter")
	push, ok := msg.(ui.PushMsg)
	if !ok {
		t.Fatalf("enter on bridge returned %#v, want PushMsg", msg)
	}
	if got := push.View.Title(); got != "g/deploy-infra #7" {
		t.Fatalf("pushed title = %q", got)
	}
	// Inaccessible downstream toasts.
	v = press(v, "j")
	_, msg = run(v, "enter")
	if tm, ok := msg.(ui.ToastMsg); !ok || tm.Text != "no access to pipeline #8" {
		t.Fatalf("got %#v, want no-access toast", msg)
	}
}

func TestGraphEnterOpensLog(t *testing.T) {
	v := loadedView(fixtureGraph())
	_, msg := run(v, "enter")
	push, ok := msg.(ui.PushMsg)
	if !ok {
		t.Fatalf("enter on job returned %#v, want PushMsg", msg)
	}
	if got := push.View.Title(); got != "compile › log" {
		t.Fatalf("pushed title = %q", got)
	}
	// A graph of another project opens logs in that project.
	v = New(newDeps(), "g/other", 7).(*View)
	nv, _ := v.Update(LoadedMsg{Key: v.key(), Graph: fixtureGraph()})
	_, msg = run(nv.(*View), "enter")
	push = msg.(ui.PushMsg)
	if key := push.View.Subscriptions()[0].Key; key != "trace:g/other:1" {
		t.Fatalf("log key = %q, want trace:g/other:1", key)
	}
}

func TestGraphUpstreamKey(t *testing.T) {
	v := loadedView(fixtureGraph())
	_, msg := run(v, "u")
	push, ok := msg.(ui.PushMsg)
	if !ok {
		t.Fatalf("u returned %#v, want PushMsg", msg)
	}
	if got := push.View.Title(); got != "g/umbrella #5" {
		t.Fatalf("pushed title = %q", got)
	}
	g := fixtureGraph()
	g.Upstream = nil
	if _, msg = run(loadedView(g), "u"); msg == nil {
		t.Fatal("u without upstream should toast")
	}
	g.Upstream = &model.PipelineRef{IID: 9, Unavailable: true}
	_, msg = run(loadedView(g), "u")
	if tm, ok := msg.(ui.ToastMsg); !ok || tm.Text != "no access to pipeline #9" {
		t.Fatalf("got %#v, want no-access toast", msg)
	}
	g.Upstream = &model.PipelineRef{Project: "x/y", Unavailable: true}
	_, msg = run(loadedView(g), "u")
	if tm, ok := msg.(ui.ToastMsg); !ok || tm.Text != "no access to x/y" {
		t.Fatalf("got %#v, want no-access toast", msg)
	}
}

func TestGraphScrollKeepsSelection(t *testing.T) {
	g := model.PipelineGraph{Pipeline: model.Pipeline{IID: 42, Status: model.StatusRunning}}
	for i := range 12 {
		var jobs []model.Job
		for j := range 8 {
			jobs = append(jobs, model.Job{Name: fmt.Sprintf("job-%d-%d", i, j), Stage: fmt.Sprintf("stage%d", i), Status: model.StatusSuccess})
		}
		g.Stages = append(g.Stages, model.Stage{Name: fmt.Sprintf("stage%d", i), Status: model.StatusSuccess, Jobs: jobs})
	}
	v := loadedView(g)
	for range 11 {
		v = press(v, "l")
	}
	for range 7 {
		v = press(v, "j")
	}
	out := uitest.Strip(v.View(100, 24))
	if !strings.Contains(out, "job-11-7") {
		t.Fatalf("selected job not visible:\n%s", out)
	}
	if !strings.Contains(out, "◂") || strings.Contains(out, "▸") {
		t.Fatalf("expected only the left marker at the far right:\n%s", out)
	}
	for _, l := range strings.Split(out, "\n") {
		if w := len([]rune(l)); w > 100 {
			t.Fatalf("line wider than 100 (%d): %q", w, l)
		}
	}
	v = press(v, "g")
	for range 11 {
		v = press(v, "h")
	}
	if out = uitest.Strip(v.View(100, 24)); !strings.Contains(out, "stage0") || !strings.Contains(out, "▸") {
		t.Fatalf("scrolling back failed:\n%s", out)
	}
}

func TestGraphDoneWhenTerminal(t *testing.T) {
	g := fixtureGraph()
	calls := 0
	fake := &gitlabtest.Fake{GetPipelineGraphFn: func(_ context.Context, project string, iid int) (model.PipelineGraph, error) {
		calls++
		if project != "g/p" || iid != 42 {
			t.Errorf("fetched %s %d", project, iid)
		}
		return g, nil
	}}
	d := newDeps()
	d.Client = fake
	v := New(d, "g/p", 42)
	job := v.Subscriptions()[0]
	if job.Key != "graph:g/p:42" || job.Interval != d.Context.Poll() {
		t.Fatalf("key/interval = %q %v", job.Key, job.Interval)
	}
	if _, done, err := job.Fetch(context.Background()); err != nil || done {
		t.Fatalf("running graph: done=%v err=%v", done, err)
	}
	g.Pipeline.Status = model.StatusSuccess
	if _, done, _ := job.Fetch(context.Background()); done {
		t.Fatal("running downstream must keep polling")
	}
	g.Downstream = []model.PipelineRef{{Status: model.StatusSuccess}, {Status: model.StatusFailed, Unavailable: true}}
	msg, done, _ := job.Fetch(context.Background())
	if !done {
		t.Fatal("all terminal should be done")
	}
	if lm, ok := msg.(LoadedMsg); !ok || lm.Key != job.Key {
		t.Fatalf("msg = %#v", msg)
	}
	// Stale results are dropped.
	lv := loadedView(fixtureGraph())
	nv, _ := lv.Update(LoadedMsg{Key: "graph:other:1", Graph: model.PipelineGraph{}})
	if len(nv.(*View).graph.Stages) != 3 {
		t.Fatal("result for a different key must be dropped")
	}
}

func TestGraphTitle(t *testing.T) {
	if got := New(newDeps(), "g/p", 3).Title(); got != "#3" {
		t.Fatalf("title = %q", got)
	}
	if got := New(newDeps(), "o/q", 3).Title(); got != "o/q #3" {
		t.Fatalf("title = %q", got)
	}
}

func graphWith(st model.Status) model.PipelineGraph {
	g := fixtureGraph()
	g.Pipeline.Status = st
	return g
}

func sendGraph(v *View, g model.PipelineGraph) tea.Msg {
	_, cmd := v.Update(LoadedMsg{Key: v.key(), Graph: g})
	if cmd == nil {
		return nil
	}
	return cmd()
}

func TestGraphNotifiesOnTransition(t *testing.T) {
	v := New(newDeps(), "g/p", 42).(*View)
	if m := sendGraph(v, graphWith(model.StatusRunning)); m != nil {
		t.Fatalf("running load notified: %#v", m)
	}
	m, ok := sendGraph(v, graphWith(model.StatusSuccess)).(ui.NotifyMsg)
	if !ok || !m.OK || m.Text != "✓ pipeline #42 passed" {
		t.Fatalf("got %#v", m)
	}
	if m := sendGraph(v, graphWith(model.StatusSuccess)); m != nil {
		t.Fatalf("second terminal load notified again: %#v", m)
	}

	w := New(newDeps(), "g/p", 42).(*View)
	sendGraph(w, graphWith(model.StatusRunning))
	m, ok = sendGraph(w, graphWith(model.StatusFailed)).(ui.NotifyMsg)
	if !ok || m.OK || m.Text != "✕ pipeline #42 failed" {
		t.Fatalf("got %#v", m)
	}
}

func TestGraphNoNotifyOnFirstLoad(t *testing.T) {
	v := New(newDeps(), "g/p", 42).(*View)
	if m := sendGraph(v, graphWith(model.StatusSuccess)); m != nil {
		t.Fatalf("first load notified: %#v", m)
	}
	if m := sendGraph(v, graphWith(model.StatusSuccess)); m != nil {
		t.Fatalf("repeat notified: %#v", m)
	}
}

func TestGraphNotifiesAgainAfterRestart(t *testing.T) {
	v := New(newDeps(), "g/p", 42).(*View)
	var got []ui.NotifyMsg
	for _, st := range []model.Status{model.StatusRunning, model.StatusSuccess, model.StatusRunning, model.StatusFailed} {
		if m, ok := sendGraph(v, graphWith(st)).(ui.NotifyMsg); ok {
			got = append(got, m)
		}
	}
	if len(got) != 2 || got[0].Text != "✓ pipeline #42 passed" || got[1].Text != "✕ pipeline #42 failed" {
		t.Fatalf("got %#v", got)
	}
}

func TestGraphNotifyNamesStatus(t *testing.T) {
	for st, want := range map[model.Status]string{model.StatusCanceled: "✕ pipeline #42 canceled", model.StatusSkipped: "✕ pipeline #42 skipped"} {
		v := New(newDeps(), "g/p", 42).(*View)
		sendGraph(v, graphWith(model.StatusRunning))
		m, ok := sendGraph(v, graphWith(st)).(ui.NotifyMsg)
		if !ok || m.OK || m.Text != want {
			t.Fatalf("%s: got %#v", st, m)
		}
	}
}

func richGraph() model.PipelineGraph {
	t0 := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	return model.PipelineGraph{
		Pipeline: model.Pipeline{
			ID:       1042,
			IID:      42,
			Status:   model.StatusRunning,
			Ref:      "feat/graph",
			SHA:      "a1b2c3d4",
			Title:    "Redesign pipeline graph with summary header, Gantt timeline and mini-log tail",
			Author:   "alice",
			Source:   "push",
			Duration: 145 * time.Second,
		},
		Stages: []model.Stage{
			{Name: "build", Status: model.StatusSuccess, Jobs: []model.Job{
				{
					ID: 1, Name: "compile", Stage: "build", Status: model.StatusSuccess,
					StartedAt: t0.Add(3 * time.Second), QueuedDuration: 3 * time.Second, Duration: 83 * time.Second,
					Runner: "linux-amd64",
				},
				{
					ID: 2, Name: "lint", Stage: "build", Status: model.StatusFailed,
					StartedAt: t0.Add(5 * time.Second), QueuedDuration: 2 * time.Second, Duration: 20 * time.Second,
					FailureMessage: "golangci-lint exited 1",
				},
			}},
			{Name: "test", Status: model.StatusRunning, Jobs: []model.Job{
				{
					ID: 3, Name: "unit", Stage: "test", Status: model.StatusRunning,
					StartedAt: t0.Add(90 * time.Second), QueuedDuration: 4 * time.Second, Duration: 54 * time.Second,
					Needs: []string{"compile"}, Coverage: 87.5, HasCoverage: true,
					Runner: "linux-amd64", FailureMessage: "script_failure",
					Artifacts: []string{"junit.xml", "coverage.out"},
				},
				{
					ID: 4, Name: "e2e", Stage: "test", Status: model.StatusManual,
					Needs: []string{"compile", "lint"}, ManualConfirm: "really run e2e?",
				},
			}},
			{Name: "deploy", Status: model.StatusCreated, Jobs: []model.Job{
				{
					ID: 5, Name: "deploy-prod", Stage: "deploy", Status: model.StatusPending,
					Needs: []string{"unit"},
				},
			}},
		},
	}
}

func TestGraphSummaryHeader(t *testing.T) {
	v := loadedView(richGraph())
	out := uitest.Strip(v.View(120, 34))
	head := strings.Split(out, "\n")[0]
	for _, want := range []string{"running", "#42", "feat/graph", "a1b2c3d4", "@alice", "push", "2:25", "✓1", "✕1", "●1", "○2", "[STAGES]"} {
		if !strings.Contains(head, want) {
			t.Fatalf("summary header missing %q:\n%s", want, head)
		}
	}
	if !strings.Contains(head, "Redesign") {
		t.Fatalf("summary header missing commit title:\n%s", head)
	}
	if w := ansi.StringWidth(head); w > 120 {
		t.Fatalf("summary header width %d > 120: %q", w, head)
	}

	// Switching to needs view updates the mode badge.
	v = press(v, "n")
	headNeeds := strings.Split(uitest.Strip(v.View(120, 34)), "\n")[0]
	if !strings.Contains(headNeeds, "[NEEDS]") || strings.Contains(headNeeds, "[STAGES]") {
		t.Fatalf("expected [NEEDS] badge in needs mode:\n%s", headNeeds)
	}

	// Narrow terminal truncates cleanly without exceeding width.
	narrowHead := strings.Split(uitest.Strip(v.View(80, 24)), "\n")[0]
	if w := ansi.StringWidth(narrowHead); w > 80 {
		t.Fatalf("narrow header width %d > 80: %q", w, narrowHead)
	}
}

func TestGraphNeedsHighlightUpstreamAndDownstream(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })

	v := loadedView(richGraph())
	// Move from build/compile to test/unit (needs: [compile]; dependents: [deploy-prod]).
	v = press(v, "l")
	raw := v.View(120, 34)
	plain := uitest.Strip(raw)

	// Stage headers include count and max duration.
	wantAll(t, plain, "test (2)", "0:54", "build (2)", "1:23")
	// Direct upstream need (compile) gets ◀ in ColorRunning; direct downstream (deploy-prod) gets ▶ in ColorAccent.
	// The active column border uses theme.Accent.
	wantAll(t, raw,
		lipgloss.NewStyle().Foreground(theme.ColorRunning).Render("◀"),
		theme.Accent.Render("▶"),
		theme.Accent.Render("│"))
	// Markers land on the right job lines and not on unrelated jobs.
	if !hasLine(plain, "compile", "◀", "│") || !hasLine(plain, "deploy-prod", "▶", "│") {
		t.Fatalf("markers missing on expected job rows:\n%s", plain)
	}
	if hasLine(plain, "lint", "◀", "│") {
		t.Fatalf("unrelated job lint should not have an upstream marker:\n%s", plain)
	}
}

func TestGraphGanttTimelineRendersAndHidesWhenShort(t *testing.T) {
	v := loadedView(richGraph())

	// Tall terminal (>= 26) renders Mini-Gantt timeline.
	tall := uitest.Strip(v.View(120, 34))
	wantAll(t, tall, "timeline", "░", "█", "queued 0:03")
	// Selected job (compile) is highlighted with ▌ in the timeline.
	if !hasLine(tall, "▌", "compile", "█") {
		t.Fatalf("expected selected job highlighted with ▌ in timeline:\n%s", tall)
	}

	// Synthetic fixture with zero StartedAt still renders fallback bars without panicking.
	wantAll(t, screen(loadedView(fixtureGraph())), "timeline", "█")

	// Short terminal (< 26) hides timeline cleanly.
	wantNone(t, uitest.Strip(v.View(120, 25)), "┌─ timeline", "░", "█")

	// Timeline scrolls vertically when there are more jobs than panel rows.
	many := model.PipelineGraph{Pipeline: model.Pipeline{IID: 99, Status: model.StatusRunning}}
	var jobs []model.Job
	for i := range 20 {
		jobs = append(jobs, model.Job{ID: i + 1, Name: fmt.Sprintf("worker-%02d", i), Stage: "run", Status: model.StatusSuccess, Duration: time.Duration(i+1) * time.Second})
	}
	many.Stages = []model.Stage{{Name: "run", Status: model.StatusSuccess, Jobs: jobs}}
	mv := loadedView(many)
	for range 19 {
		mv = press(mv, "j")
	}
	wantAll(t, uitest.Strip(mv.View(120, 28)), "/20)", "worker-19")
}

func TestGraphResponsiveShortTerminal(t *testing.T) {
	v := loadedView(richGraph())
	if out := v.View(0, 10); out != "" {
		t.Fatalf("expected empty output for width 0, got %q", out)
	}
	sizes := [][2]int{{1, 5}, {4, 15}, {15, 26}, {20, 30}, {80, 10}, {80, 15}, {80, 20}, {80, 25}, {80, 26}, {100, 24}, {120, 26}, {120, 34}}
	for _, tailOpen := range []bool{false, true} {
		v.tailOpen = tailOpen
		for _, sz := range sizes {
			t.Run(fmt.Sprintf("tail=%v/%dx%d", tailOpen, sz[0], sz[1]), func(t *testing.T) {
				out := v.View(sz[0], sz[1])
				uitest.AssertFits(t, out, sz[0], sz[1])
				if sz[1] < 26 {
					wantNone(t, uitest.Strip(out), "┌─ timeline", "┌─ log tail")
				}
			})
		}
	}
}

func TestGraphJumpNextFailed(t *testing.T) {
	// No failed jobs -> toast.
	noFail := model.PipelineGraph{
		Pipeline: model.Pipeline{IID: 1, Status: model.StatusSuccess},
		Stages: []model.Stage{
			{Name: "build", Status: model.StatusSuccess, Jobs: []model.Job{
				{ID: 1, Name: "compile", Stage: "build", Status: model.StatusSuccess},
			}},
		},
	}
	v := loadedView(noFail)
	v, msg := run(v, "f")
	if tm, ok := msg.(ui.ToastMsg); !ok || tm.Text != "no failed jobs" {
		t.Fatalf("expected 'no failed jobs' toast, got %#v", msg)
	}
	if c, _ := v.current(); c.job.Name != "compile" {
		t.Fatalf("selection moved unexpectedly to %q", c.job.Name)
	}

	// Multiple failed jobs -> cycles through them in column-major order.
	g := richGraph()
	g.Stages[1].Jobs[1].Status = model.StatusFailed // e2e is also failed (lint is col 0 row 1, e2e is col 1 row 1)
	v = loadedView(g)
	v, msg = run(v, "f")
	if msg != nil {
		t.Fatalf("unexpected msg on jump: %#v", msg)
	}
	if c, _ := v.current(); c.job.Name != "lint" {
		t.Fatalf("first f jumped to %q, want lint", c.job.Name)
	}
	v, _ = run(v, "f")
	if c, _ := v.current(); c.job.Name != "e2e" {
		t.Fatalf("second f jumped to %q, want e2e", c.job.Name)
	}
	v, _ = run(v, "f")
	if c, _ := v.current(); c.job.Name != "lint" {
		t.Fatalf("third f should wrap to lint, got %q", c.job.Name)
	}
}

func TestGraphEnrichedDetailFields(t *testing.T) {
	v := loadedView(richGraph())
	// Select test/unit which has runner, queued, coverage, failureMessage, dependents, artifacts.
	v = press(v, "l")
	// Side-by-side at 150x34 gives detail full dock height so both failure and coverage show.
	out := uitest.Strip(v.View(150, 34))
	for _, want := range []string{"linux-amd64", "0:04", "87.5%", "script_failure", "deploy-prod", "junit.xml, coverage.out"} {
		if !strings.Contains(out, want) {
			t.Fatalf("detail box missing %q:\n%s", want, out)
		}
	}

	// Select build/compile at stacked 120x34 which has HasCoverage == false -> should not show coverage.
	v = press(v, "h")
	out2 := uitest.Strip(v.View(120, 34))
	lines2 := strings.Split(out2, "\n")
	detail2 := strings.Join(lines2[len(lines2)-detailLines:], "\n")
	if strings.Contains(detail2, "coverage") {
		t.Fatalf("detail box should omit coverage when HasCoverage is false:\n%s", detail2)
	}
}

func TestGraphTailZeroCallsWhenClosed(t *testing.T) {
	fake := &gitlabtest.Fake{}
	d := newDeps()
	d.Client = fake
	v := New(d, "g/p", 42).(*View)
	nv, _ := v.Update(LoadedMsg{Key: v.key(), Graph: richGraph()})
	v = nv.(*View)

	for _, k := range []string{"j", "l", "k", "h", "n", "n", "f"} {
		v = press(v, k)
		_ = v.View(120, 34)
		if subs := v.Subscriptions(); len(subs) != 1 || subs[0].Key != "graph:g/p:42" {
			t.Fatalf("expected only graph subscription while tail closed, got %#v", subs)
		}
	}
	for _, name := range fake.CallNames() {
		if name == "JobTrace" || name == "GetJob" {
			t.Fatalf("unexpected %s call while tail is closed", name)
		}
	}
}

func TestGraphTailTogglesAndStreams(t *testing.T) {
	var traceOffsets []int64
	chunk1 := []byte("2026-11-27T10:00:00.000Z 00O line one\n2026-11-27T10:00:01.000Z 00O line two\n")
	fake := &gitlabtest.Fake{
		GetJobFn: func(_ context.Context, _ string, jobID int) (model.JobState, error) {
			if jobID == 1 {
				return model.JobState{ID: 1, Name: "compile", Status: model.StatusSuccess}, nil
			}
			return model.JobState{ID: jobID, Name: "unit", Status: model.StatusRunning}, nil
		},
		JobTraceFn: func(_ context.Context, _ string, jobID int, offset int64) ([]byte, int64, error) {
			traceOffsets = append(traceOffsets, offset)
			if jobID == 1 && offset == 0 {
				return chunk1, int64(len(chunk1)), nil
			}
			return nil, offset, nil
		},
	}
	const graph, tail1, tail3 = poller.Key("graph:g/p:42"), poller.Key("tail:g/p:1"), poller.Key("tail:g/p:3")
	v := viewWith(fake, false, fixtureGraph())

	// Bridge job refuses to open tail.
	vb, msg := run(press(v, "l", "l"), "t") // deploy/trigger-deploy (bridge)
	if _, ok := msg.(ui.ToastMsg); !ok {
		t.Fatalf("expected toast when toggling tail on bridge job, got %#v", msg)
	}
	wantSubs(t, vb, graph)

	// Move back to build/compile (ID 1) and open tail.
	v, msg = run(press(vb, "h", "h"), "t")
	if msg != nil {
		t.Fatalf("unexpected msg on opening tail: %#v", msg)
	}
	wantSubs(t, v, graph, tail1)

	// Fetch #1 streams chunk1 from offset 0; the tail panel replaces the
	// timeline and shows lines with the runner 19 timestamp prefix stripped.
	v = feed(v, fetchOnce(t, v.Subscriptions()[1], false))
	rendered := screen(v)
	wantAll(t, rendered, "line one", "line two")
	wantNone(t, rendered, "timeline", "2026-11-27T10:00:00")

	// Subscriptions() again reuses the same closure (offset preserved).
	wantSubs(t, v, graph, tail1)
	m2 := fetchOnce(t, v.Subscriptions()[1], true)
	if !slices.Equal(traceOffsets, []int64{0, int64(len(chunk1))}) {
		t.Fatalf("expected incremental offsets [0 %d], got %v", len(chunk1), traceOffsets)
	}
	v = feed(v, m2)

	// Once terminal and complete, job 1 is cached and no longer subscribed.
	wantSubs(t, v, graph)

	// Move to test/unit (ID 3): subscribes to its tail.
	v = press(v, "l")
	wantSubs(t, v, graph, tail3)

	// Stale tailMsg and ErrMsg for job 1 are dropped while unit is selected.
	v = feed(v, tailMsg{Key: tail1, JobID: 1, Chunk: []byte("stale\n")})
	v = feed(v, poller.ErrMsg{Key: tail1, Err: fmt.Errorf("stale error")})
	wantNone(t, screen(v), "stale")

	// Back on compile the cache serves the lines and nothing is subscribed.
	v = press(v, "h")
	wantSubs(t, v, graph)
	wantAll(t, screen(v), "line one", "line two")

	// Pressing t closes the tail and restores the timeline.
	v, _ = run(v, "t")
	wantSubs(t, v, graph)
	wantAll(t, screen(v), "timeline")
}

func runAll(v *View, m tea.KeyMsg) (*View, []tea.Msg) {
	nv, cmd := v.Update(m)
	return nv.(*View), uitest.Msgs(cmd)
}

func hasToastAndRefresh(msgs []tea.Msg, wantToast string) bool {
	var gotToast, gotRefresh bool
	for _, m := range msgs {
		switch tm := m.(type) {
		case ui.ToastMsg:
			gotToast = gotToast || tm.Text == wantToast
		case ui.RefreshMsg:
			gotRefresh = true
		}
	}
	return gotToast && gotRefresh
}

func TestGraphRetryCancelJobAndPipeline(t *testing.T) {
	cases := []struct {
		name string
		run  func(*testing.T)
	}{
		{"read-only token opens nothing", readOnlyOpensNothing},
		{"cancel on a passed job is refused", cancelPassedJobRefused},
		{"retry job", retryJob},
		{"cancel running job", cancelRunningJob},
		{"bridge job refuses retry", bridgeRefusesRetry},
		{"retry pipeline", retryPipeline},
		{"cancel pipeline", cancelPipeline},
		{"cancel on a terminal pipeline is refused", cancelTerminalPipelineRefused},
	}
	for _, c := range cases {
		t.Run(c.name, c.run)
	}
}

func readOnlyOpensNothing(t *testing.T) {
	v := viewWith((&writeLog{}).fake(), false, fixtureGraph())
	for _, k := range []string{"r", "R", "c", "C", "p"} {
		v, msgs := runAll(v, uitest.Key(k))
		wantRefused(t, v, msgs, "read-only token (needs api scope)")
	}
}

// The selected job is build/compile (ID 1, success: retryable via fallback, not cancelable).
func cancelPassedJobRefused(t *testing.T) {
	v := viewWith((&writeLog{}).fake(), true, fixtureGraph())
	v, msgs := runAll(v, uitest.Key("c"))
	wantRefused(t, v, msgs, "job compile is not cancelable")
}

func retryJob(t *testing.T) {
	log := &writeLog{}
	v := viewWith(log.fake(), true, fixtureGraph())
	v, msgs := runAll(v, uitest.Key("r"))
	wantOpened(t, v, msgs)
	wantAll(t, screen(v), "Retry job compile?")
	v, msgs = runAll(v, uitest.Key("y"))
	if v.CapturingInput() || !slices.Equal(log.retriedJobs, []int{1}) || !hasToastAndRefresh(msgs, "retried job compile") {
		t.Fatalf("retry: capturing=%v retried=%v msgs=%#v", v.CapturingInput(), log.retriedJobs, msgs)
	}
	wantAction(t, msgs, telemetry.ActionRetryJob)
}

// test/unit (ID 3) is running: cancelable, not retryable.
func cancelRunningJob(t *testing.T) {
	log := &writeLog{}
	v := press(viewWith(log.fake(), true, fixtureGraph()), "l")
	v, msgs := runAll(v, uitest.Key("r"))
	wantRefused(t, v, msgs, "job unit is not retryable")
	v, _ = runAll(v, uitest.Key("c"))
	_, msgs = runAll(v, uitest.Key("enter"))
	if !slices.Equal(log.canceledJobs, []int{3}) || !hasToastAndRefresh(msgs, "canceled job unit") {
		t.Fatalf("cancel: ids=%v msgs=%#v", log.canceledJobs, msgs)
	}
	wantAction(t, msgs, telemetry.ActionCancelJob)
}

func bridgeRefusesRetry(t *testing.T) {
	v := press(viewWith((&writeLog{}).fake(), true, fixtureGraph()), "l", "l") // deploy/trigger-deploy
	v, msgs := runAll(v, uitest.Key("r"))
	if v.CapturingInput() || len(msgs) != 1 {
		t.Fatalf("bridge retry should refuse with a toast: capturing=%v msgs=%#v", v.CapturingInput(), msgs)
	}
}

func retryPipeline(t *testing.T) {
	log := &writeLog{}
	_, msgs := confirmAction(t, viewWith(log.fake(), true, fixtureGraph()), "R")
	if !slices.Equal(log.retriedPipes, []int{1042}) || !hasToastAndRefresh(msgs, "retried pipeline #42") {
		t.Fatalf("RetryPipeline: ids=%v msgs=%#v", log.retriedPipes, msgs)
	}
	wantAction(t, msgs, telemetry.ActionRetryPipeline)
}

func cancelPipeline(t *testing.T) {
	log := &writeLog{}
	_, msgs := confirmAction(t, viewWith(log.fake(), true, fixtureGraph()), "C")
	if !slices.Equal(log.canceledPipes, []int{1042}) || !hasToastAndRefresh(msgs, "canceled pipeline #42") {
		t.Fatalf("CancelPipeline: ids=%v msgs=%#v", log.canceledPipes, msgs)
	}
	wantAction(t, msgs, telemetry.ActionCancelPipeline)
}

func cancelTerminalPipelineRefused(t *testing.T) {
	term := fixtureGraph()
	term.Pipeline.Status = model.StatusSuccess
	v := viewWith((&writeLog{}).fake(), true, term)
	v, msgs := runAll(v, uitest.Key("C"))
	wantRefused(t, v, msgs, "pipeline #42 is not cancelable")
}

func TestGraphPlayManualWithVariablesAndConfirm(t *testing.T) {
	var playedID int
	var playedVars []model.Variable
	fake := &gitlabtest.Fake{
		PlayJobFn: func(_ context.Context, _ string, jobID int, vars []model.Variable) (model.JobState, error) {
			playedID = jobID
			playedVars = vars
			return model.JobState{ID: jobID, Name: "e2e", Status: model.StatusPending}, nil
		},
	}
	v := viewWith(fake, true, fixtureGraph())

	// Pressing 'p' on non-manual job compile refuses with toast.
	v, msgs := runAll(v, uitest.Key("p"))
	wantRefused(t, v, msgs, "job compile is not playable")

	// Move to test/e2e (ID 4, manual, ManualConfirm: "really run e2e?").
	v, msgs = runAll(press(v, "l", "j"), uitest.Key("p"))
	wantOpened(t, v, msgs)
	wantAll(t, screen(v), "Play job e2e", "really run e2e?")

	// Add a variable row (ctrl+a), type DEPLOY_ENV=secret-val, submit (ctrl+s).
	v, _ = runAll(v, uitest.Key("ctrl+a"))
	for _, r := range "DEPLOY_ENV=secret-val" {
		v, _ = runAll(v, uitest.Key(string(r)))
	}
	v, msgs = runAll(v, uitest.Key("ctrl+s"))
	if playedID != 0 {
		t.Fatalf("manual_confirmation must require a confirm step before PlayJob: playedID=%d", playedID)
	}
	wantOpened(t, v, msgs)
	confirmOut := screen(v)
	wantAll(t, confirmOut, "really run e2e?")
	wantNone(t, confirmOut, "secret-val")

	// Confirm with 'y': PlayJob gets the variables; the toast has no values.
	v, msgs = runAll(v, uitest.Key("y"))
	if v.CapturingInput() {
		t.Fatal("confirm modal should close after y")
	}
	if playedID != 4 || len(playedVars) != 1 || playedVars[0] != (model.Variable{Key: "DEPLOY_ENV", Value: "secret-val"}) {
		t.Fatalf("PlayJob args wrong: id=%d vars=%+v", playedID, playedVars)
	}
	if !hasToastAndRefresh(msgs, "played job e2e") {
		t.Fatalf("expected played toast + refresh, got %#v", msgs)
	}
	wantAction(t, msgs, telemetry.ActionPlayJob)
	wantNone(t, fmt.Sprint(msgs), "secret-val")
}

func TestGraphActionErrorToasts(t *testing.T) {
	fake := &gitlabtest.Fake{
		RetryJobFn: func(context.Context, string, int) (model.JobState, error) {
			return model.JobState{}, fmt.Errorf("HTTP 403\nforbidden action")
		},
		PlayJobFn: func(context.Context, string, int, []model.Variable) (model.JobState, error) {
			return model.JobState{}, fmt.Errorf("HTTP 400 bad request")
		},
	}
	g := fixtureGraph()
	g.Stages[1].Jobs[1].ManualConfirm = "" // test direct play without extra confirm
	d := newDeps()
	d.Client = fake
	d.CanWrite = true
	v := New(d, "g/p", 42).(*View)
	nv, _ := v.Update(LoadedMsg{Key: v.key(), Graph: g})
	v = nv.(*View)

	// Retry job error produces flattened toast, leaves modal closed.
	v, _ = runAll(v, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("r")})
	v, msgs := runAll(v, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	if v.CapturingInput() {
		t.Fatal("modal must not remain stuck after confirm")
	}
	if len(msgs) != 1 || msgs[0] != (ui.ToastMsg{Text: "HTTP 403 forbidden action"}) {
		t.Fatalf("expected error toast, got %#v", msgs)
	}

	// Play job error produces toast, leaves form closed.
	v = press(v, "l", "j")
	v, _ = runAll(v, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("p")})
	v, msgs = runAll(v, tea.KeyMsg{Type: tea.KeyCtrlS})
	if v.CapturingInput() {
		t.Fatal("play form must not remain stuck after submit")
	}
	if len(msgs) != 1 || msgs[0] != (ui.ToastMsg{Text: "HTTP 400 bad request"}) {
		t.Fatalf("expected play error toast, got %#v", msgs)
	}
}

func TestGraphDockFillsHeight(t *testing.T) {
	for _, sz := range [][2]int{{118, 33}, {200, 50}} {
		t.Run(fmt.Sprintf("%dx%d", sz[0], sz[1]), func(t *testing.T) {
			out := uitest.Strip(loadedView(richGraph()).View(sz[0], sz[1]))
			uitest.AssertFits(t, out, sz[0], sz[1])
			lines := strings.Split(out, "\n")
			if len(lines) != sz[1] {
				t.Fatalf("rendered %d lines, want %d:\n%s", len(lines), sz[1], out)
			}
			if run := longestBlankRun(lines); run > 1 {
				t.Fatalf("run of %d blank lines:\n%s", run, out)
			}
			last := lines[len(lines)-1]
			if !strings.HasPrefix(last, "└") || !strings.HasSuffix(last, "┘") {
				t.Fatalf("last line should be dock bottom border, got %q", last)
			}
		})
	}
}

// longestBlankRun is the length of the longest run of blank lines.
func longestBlankRun(lines []string) int {
	longest, cur := 0, 0
	for _, l := range lines {
		if strings.TrimSpace(l) != "" {
			cur = 0
			continue
		}
		cur++
		longest = max(longest, cur)
	}
	return longest
}

func TestGraphDockSideBySideAt140(t *testing.T) {
	for _, w := range []int{140, 200} {
		t.Run(fmt.Sprint(w), func(t *testing.T) {
			out := uitest.Strip(loadedView(richGraph()).View(w, 34))
			lines := strings.Split(out, "\n")
			i := slices.IndexFunc(lines, func(l string) bool { return containsAll(l, []string{"┌─ timeline", "┌─ compile"}) })
			if i < 0 {
				t.Fatalf("expected timeline and detail side by side on the same top border line:\n%s", out)
			}
			l := lines[i]
			if got, want := ansi.StringWidth(l[:strings.Index(l, "┌─ compile")]), w*56/100+1; got != want {
				t.Fatalf("timeline left width + spacer = %d, want %d\nline: %q", got, want, l)
			}
			last := lines[len(lines)-1]
			if strings.Count(last, "└") != 2 || strings.Count(last, "┘") != 2 {
				t.Fatalf("expected both dock panels to stretch to the bottom line, got %q", last)
			}
		})
	}
}

func TestGraphDockStacksBelow140(t *testing.T) {
	for _, w := range []int{80, 118, 139} {
		t.Run(fmt.Sprint(w), func(t *testing.T) {
			out := uitest.Strip(loadedView(richGraph()).View(w, 34))
			uitest.AssertFits(t, out, w, 0)
			lines := strings.Split(out, "\n")
			tlTop := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "┌─ timeline") })
			detTop := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "┌─ compile") })
			if tlTop < 0 || detTop < 0 {
				t.Fatalf("missing stacked timeline/detail borders (tlTop=%d detTop=%d):\n%s", tlTop, detTop, out)
			}
			tlBot := tlTop + slices.IndexFunc(lines[tlTop:], func(l string) bool { return strings.HasPrefix(l, "└") })
			if tlBot <= tlTop || tlBot >= detTop {
				t.Fatalf("expected timeline stacked above detail (tlTop=%d tlBot=%d detTop=%d):\n%s", tlTop, tlBot, detTop, out)
			}
		})
	}
}

func TestTimelineAxisTicks(t *testing.T) {
	// Test bar widths 40 (w=80 stacked), 60 (w=100 stacked), and 120 (w=286 side-by-side)
	// across short (2m), medium (10m), and long (45m) spans so coarser steps kick in without collisions.
	for _, span := range []time.Duration{95 * time.Second, 10 * time.Minute, 45 * time.Minute} {
		g := model.PipelineGraph{
			Pipeline: model.Pipeline{IID: 42, Status: model.StatusSuccess, Duration: span},
			Stages: []model.Stage{
				{Name: "build", Status: model.StatusSuccess, Jobs: []model.Job{
					{ID: 1, Name: "compile", Stage: "build", Status: model.StatusSuccess, Duration: span},
				}},
			},
		}
		for _, w := range []int{80, 100, 286} {
			t.Run(fmt.Sprintf("%v/%d", span, w), func(t *testing.T) { checkAxisRows(t, g, w) })
		}
	}
}

var validAxisToken = regexp.MustCompile(`^(\d+s|\d+m(\d{2})?|\d+h(\d{2})?)$`)

// checkAxisRows renders g at width w and checks the timeline's axis rows.
func checkAxisRows(t *testing.T, g model.PipelineGraph, w int) {
	t.Helper()
	out := uitest.Strip(loadedView(g).View(w, 34))
	lines := strings.Split(out, "\n")
	tlTop := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "┌─ timeline") })
	if tlTop < 0 || tlTop+2 >= len(lines) {
		t.Fatalf("timeline not rendered:\n%s", out)
	}
	labelLine, axisLine := lines[tlTop+1], lines[tlTop+2]
	if w >= 140 { // side by side: slice to the timeline panel
		leftW := w * 56 / 100
		labelLine, axisLine = ansi.Truncate(labelLine, leftW, ""), ansi.Truncate(axisLine, leftW, "")
	}
	wantAll(t, labelLine, "0s")
	wantAll(t, axisLine, "├", "┼", "─")
	// Labels must not collide: every token in the label row is one valid time label.
	tokens := strings.Fields(strings.TrimSuffix(strings.TrimPrefix(labelLine, "│"), "│"))
	if len(tokens) < 2 {
		t.Fatalf("expected at least 2 axis labels, got %v in %q", tokens, labelLine)
	}
	for _, tok := range tokens {
		if !validAxisToken.MatchString(tok) {
			t.Fatalf("collided or invalid axis label token %q in %q", tok, labelLine)
		}
	}
}

func TestTimelineNowLineWhileRunning(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })

	t.Run("running pipeline draws the now line", nowLineRunning)
	t.Run("live job shows elapsed time", nowLineLiveJob)
	t.Run("finished pipeline omits it", nowLineFinished)
}

// Running pipeline shows ▼ on axis and ┃ on rows where empty.
func nowLineRunning(t *testing.T) {
	runRaw := loadedView(richGraph()).View(120, 34)
	tlLines := extractTimelineLines(t, uitest.Strip(runRaw))
	joined := strings.Join(tlLines, "\n")
	if !strings.Contains(tlLines[2], "▼") {
		t.Fatalf("running pipeline axis should show ▼:\n%s", joined)
	}
	if !strings.Contains(strings.Join(tlLines[3:len(tlLines)-2], "\n"), "┃") {
		t.Fatalf("running pipeline should draw ┃ now line on timeline rows:\n%s", joined)
	}
	wantAll(t, runRaw, theme.Accent.Render("▼"))
}

// Production New() defaults now to time.Now, and a live running job with
// StartedAt != 0 and Duration == 0 (GitLab GraphQL returns duration: null
// while running) renders live elapsed time and a run bar up to now.
func nowLineLiveJob(t *testing.T) {
	prodView := New(newDeps(), "g/p", 42).(*View)
	if prodView.now == nil {
		t.Fatal("New() must initialize v.now to time.Now")
	}
	liveGraph := richGraph()
	liveGraph.Stages[1].Jobs[0].Duration = 0 // running job with duration: null
	prodView.now = func() time.Time { return time.Date(2026, 11, 27, 10, 2, 25, 0, time.UTC) }
	prodView = press(feed(prodView, LoadedMsg{Key: prodView.key(), Graph: liveGraph}), "l") // select test/unit
	liveRaw := prodView.View(150, 34)
	wantAll(t, uitest.Strip(liveRaw), "0:55")
	wantAll(t, liveRaw, theme.StatusStyle(model.StatusRunning).Background(theme.ColorSelected).Render("    0:55"))
}

// Finished pipeline omits ▼ and ┃ from axis and job rows.
func nowLineFinished(t *testing.T) {
	doneGraph := richGraph()
	doneGraph.Pipeline.Status = model.StatusSuccess
	doneGraph.Stages[1].Jobs[0].Status = model.StatusSuccess
	doneTL := extractTimelineLines(t, screen(loadedView(doneGraph)))
	wantNone(t, strings.Join(doneTL[2:len(doneTL)-2], "\n"), "▼", "┃")
}

func extractTimelineLines(t *testing.T, plain string) []string {
	t.Helper()
	lines := strings.Split(plain, "\n")
	start, end := -1, -1
	for i, l := range lines {
		if strings.Contains(l, "┌─ timeline") {
			start = i
			continue
		}
		if start >= 0 && strings.HasPrefix(l, "└") {
			end = i
			break
		}
	}
	if start < 0 || end <= start {
		t.Fatalf("could not find timeline box in:\n%s", plain)
	}
	return lines[start : end+1]
}

func TestTimelineStageGroups(t *testing.T) {
	tl := extractTimelineLines(t, screen(loadedView(richGraph())))
	body := tl[3 : len(tl)-2] // between axis and legend
	// Only the first job of a stage shows the stage name.
	rows := map[string]int{}
	for _, jc := range []struct {
		job, stage string
		first      bool
	}{{"compile", "build", true}, {"lint", "build", false}, {"unit", "test", true}, {"e2e", "test", false}} {
		for _, l := range body {
			if strings.Contains(l, jc.job) {
				rows[jc.stage]++
				if strings.Contains(l, jc.stage) != jc.first {
					t.Fatalf("job %s: stage name shown = %v, want %v: %q", jc.job, !jc.first, jc.first, l)
				}
			}
		}
	}
	if rows["build"] != 2 || rows["test"] != 2 {
		t.Fatalf("expected all build/test jobs in timeline (%v):\n%s", rows, strings.Join(tl, "\n"))
	}
	if sep := countSeparatorRows(body); sep < 2 {
		t.Fatalf("expected empty separator rows between the 3 stage groups, got %d:\n%s", sep, strings.Join(tl, "\n"))
	}
}

// countSeparatorRows counts timeline rows with nothing but the now line inside.
func countSeparatorRows(body []string) int {
	n := 0
	for _, l := range body {
		inner := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(l, "│"), "│"))
		if strings.TrimSpace(strings.ReplaceAll(inner, "┃", "")) == "" {
			n++
		}
	}
	return n
}

func TestTimelineManualPlaceholder(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })

	v := loadedView(richGraph())
	raw := v.View(120, 34)
	plain := uitest.Strip(raw)
	tl := extractTimelineLines(t, plain)
	var e2eLine, compileLine string
	for _, l := range tl[3 : len(tl)-2] {
		if strings.Contains(l, "compile") {
			compileLine = l
		}
		if strings.Contains(l, "e2e") {
			e2eLine = l
		}
	}
	if e2eLine == "" || !strings.Contains(e2eLine, "┄┄┄") || !strings.Contains(e2eLine, "manual") {
		t.Fatalf("manual job e2e should show ┄┄┄ placeholder and manual duration:\n%s", strings.Join(tl, "\n"))
	}
	// e2e needs compile; its ┄┄┄ should start at or after compile's bar start, not at bar column 0.
	compileBarStart := strings.Index(compileLine, "░")
	if compileBarStart < 0 {
		compileBarStart = strings.Index(compileLine, "█")
	}
	e2ePlaceholderStart := strings.Index(e2eLine, "┄┄┄")
	compileBarCol := ansi.StringWidth(compileLine[:compileBarStart])
	e2ePlaceholderCol := ansi.StringWidth(e2eLine[:e2ePlaceholderStart])
	if e2ePlaceholderCol <= compileBarCol {
		t.Fatalf("e2e placeholder col (%d) should sit after its needs start (%d):\ncompile: %q\ne2e:     %q",
			e2ePlaceholderCol, compileBarCol, compileLine, e2eLine)
	}
	if !strings.Contains(raw, theme.StatusStyle(model.StatusManual).Render("┄┄┄")) {
		t.Fatalf("expected ┄┄┄ in theme Manual colour")
	}
}

func TestTimelineDepMarks(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })

	v := loadedView(richGraph())
	// Select test/unit (needs: compile, dependents: deploy-prod).
	v = press(v, "l")
	raw := v.View(120, 34)
	tl := extractTimelineLines(t, uitest.Strip(raw))
	var gotUp, gotDown bool
	for _, l := range tl[3 : len(tl)-2] {
		if strings.Contains(l, "compile") && strings.Contains(l, "◀") {
			gotUp = true
		}
		if strings.Contains(l, "deploy-prod") && strings.Contains(l, "▶") {
			gotDown = true
		}
		if strings.Contains(l, "lint") && (strings.Contains(l, "◀") || strings.Contains(l, "▶")) {
			t.Fatalf("unrelated job lint must not have dep mark in timeline: %q", l)
		}
	}
	if !gotUp || !gotDown {
		t.Fatalf("timeline missing dep marks (up=%v down=%v):\n%s", gotUp, gotDown, strings.Join(tl, "\n"))
	}
	if !strings.Contains(raw, theme.Accent2.Render("◀")) || !strings.Contains(raw, theme.Accent2.Render("▶")) {
		t.Fatalf("expected timeline ◀ and ▶ in theme.Accent2")
	}
}

func TestGraphDetailKeyValues(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })

	d := newDeps()
	d.CanWrite = true
	v := New(d, "g/p", 42).(*View)
	nv, _ := v.Update(LoadedMsg{Key: v.key(), Graph: richGraph()})
	v = nv.(*View)

	// Side-by-side at 160x34 so all detail rows are visible.
	raw := v.View(160, 34)
	plain := uitest.Strip(raw)
	// Row 1 of compile detail: status pill + bold duration + queued.
	if !strings.Contains(plain, " ✓ passed ") || !strings.Contains(plain, "1:23") || !strings.Contains(plain, "queued 0:03") {
		t.Fatalf("compile detail row 1 missing pill/duration/queued:\n%s", plain)
	}
	for _, key := range []string{"stage", "runner", "needs", "dependents", "artifacts", "allow fail"} {
		if !strings.Contains(plain, key) {
			t.Fatalf("compile detail missing key %q:\n%s", key, plain)
		}
	}
	// On non-manual compile, 'p play' must be dimmed.
	if !strings.Contains(raw, theme.Dim.Render("p play")) {
		t.Fatalf("disabled action 'p play' should be drawn in theme.Dim")
	}

	// Move to build/lint (failed): shows failure row in Fail colour.
	v = press(v, "j")
	rawLint := v.View(160, 34)
	if !strings.Contains(uitest.Strip(rawLint), "failure") || !strings.Contains(rawLint, theme.StatusStyle(model.StatusFailed).Render("golangci-lint exited 1")) {
		t.Fatalf("failed job detail missing failure row in Fail colour:\n%s", uitest.Strip(rawLint))
	}

	// Move to test/e2e (manual): shows confirm row and needs in Accent2.
	v = press(v, "l")
	rawE2E := v.View(160, 34)
	if !strings.Contains(uitest.Strip(rawE2E), "confirm") || !strings.Contains(uitest.Strip(rawE2E), "really run e2e?") {
		t.Fatalf("manual job detail missing confirm row:\n%s", uitest.Strip(rawE2E))
	}
	if !strings.Contains(rawE2E, theme.Accent2.Render("compile, lint")) {
		t.Fatalf("needs value should be drawn in theme.Accent2")
	}

	// Bridge job shows downstream row.
	fv := loadedView(fixtureGraph())
	fv = press(fv, "l", "l") // deploy/trigger-deploy
	plainBridge := uitest.Strip(fv.View(160, 34))
	if !strings.Contains(plainBridge, "downstream") || !strings.Contains(plainBridge, "g/deploy-infra #7") {
		t.Fatalf("bridge job detail missing downstream row:\n%s", plainBridge)
	}
}

func TestGraphDetailTailUsesCacheOnly(t *testing.T) {
	fake := &gitlabtest.Fake{}
	d := newDeps()
	d.Client = fake
	v := New(d, "g/p", 42).(*View)
	nv, _ := v.Update(LoadedMsg{Key: v.key(), Graph: richGraph()})
	v = nv.(*View)

	// Side-by-side at 160x38 leaves spare rows for recent output.
	out := uitest.Strip(v.View(160, 38))
	if !strings.Contains(out, "recent output") || !strings.Contains(out, "t to load log tail") {
		t.Fatalf("detail box with empty cache should show recent output rule and hint:\n%s", out)
	}
	if subs := v.Subscriptions(); len(subs) != 1 || subs[0].Key != "graph:g/p:42" {
		t.Fatalf("detail recent output must not add subscriptions, got %#v", subs)
	}
	if calls := fake.CallNames(); len(calls) != 0 {
		t.Fatalf("detail recent output must make zero client calls, got %v", calls)
	}

	// Populate cache via existing tail entry and verify detail displays cached lines with zero calls.
	e := v.ensureTailEntry(1)
	e.doc.Append([]byte("step 1 compiling\nstep 2 done\n"))
	e.terminal = true
	outCached := uitest.Strip(v.View(160, 38))
	if !strings.Contains(outCached, "step 1 compiling") || !strings.Contains(outCached, "step 2 done") {
		t.Fatalf("detail box should display cached tail lines:\n%s", outCached)
	}
	if subs := v.Subscriptions(); len(subs) != 1 || subs[0].Key != "graph:g/p:42" {
		t.Fatalf("detail cached read must not add subscriptions, got %#v", subs)
	}
	if calls := fake.CallNames(); len(calls) != 0 {
		t.Fatalf("detail cached read must make zero client calls, got %v", calls)
	}
}

func TestGraphWidthAndTheme(t *testing.T) {
	if err := theme.Apply("tech-innovation"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = theme.Apply("") })

	v := loadedView(richGraph())
	for _, sz := range [][2]int{{80, 33}, {118, 33}, {200, 50}} {
		out := v.View(sz[0], sz[1])
		lines := strings.Split(out, "\n")
		if len(lines) > sz[1] {
			t.Fatalf("%dx%d: rendered %d lines > %d", sz[0], sz[1], len(lines), sz[1])
		}
		for i, l := range lines {
			if w := ansi.StringWidth(l); w > sz[0] {
				t.Fatalf("%dx%d line %d width %d > %d: %q", sz[0], sz[1], i, w, sz[0], uitest.Strip(l))
			}
		}
	}
}

func TestTailDroppedChunkRefetched(t *testing.T) {
	var offsets []int64
	fake := &gitlabtest.Fake{
		GetJobFn: func(_ context.Context, _ string, jobID int) (model.JobState, error) {
			return model.JobState{ID: jobID, Name: "compile", Status: model.StatusRunning}, nil
		},
		JobTraceFn: func(_ context.Context, _ string, _ int, offset int64) ([]byte, int64, error) {
			offsets = append(offsets, offset)
			return []byte("line\n"), offset + 5, nil
		},
	}
	d := newDeps()
	d.Client = fake
	v := New(d, "g/p", 42).(*View)
	nv, _ := v.Update(LoadedMsg{Key: v.key(), Graph: fixtureGraph()})
	v = nv.(*View)
	v, _ = run(v, "t")
	fetch := v.Subscriptions()[1].Fetch
	dropped, _, _ := fetch(context.Background()) // never delivered
	again, _, _ := fetch(context.Background())
	if len(offsets) != 2 || offsets[0] != 0 || offsets[1] != 0 {
		t.Fatalf("offsets = %v, want the dropped chunk refetched from 0", offsets)
	}
	nv, _ = v.Update(again)
	v = nv.(*View)
	nv, _ = v.Update(dropped) // late duplicate is ignored
	v = nv.(*View)
	if got := v.tailCache[1].doc.Bytes(); got != 5 {
		t.Fatalf("doc bytes = %d, want 5", got)
	}
	_, _, _ = fetch(context.Background())
	if offsets[2] != 5 {
		t.Fatalf("third fetch offset = %d, want 5", offsets[2])
	}
}

// A pipeline ref with hidden characters shows a visible marker in the retry
// confirm (audit finding 4).
func TestGraphRetryConfirmMarksHiddenRefCharacters(t *testing.T) {
	for _, ref := range []string{"ma\u200bin", "main\u200d"} {
		g := fixtureGraph()
		g.Pipeline.Ref = ref
		v := viewWith((&writeLog{}).fake(), true, g)
		v, _ = runAll(v, uitest.Key("R"))
		out := screen(v)
		line := ""
		for _, l := range strings.Split(out, "\n") {
			if strings.Contains(l, "Retry pipeline #42") {
				line = l
			}
		}
		if !strings.Contains(line, "(ma") || !strings.Contains(line, "\ufffd") || strings.ContainsAny(line, "\u200b\u200d") {
			t.Errorf("ref %q: hidden character not shown as U+FFFD:\n%s", ref, out)
		}
	}
}

func TestTailCapStopsPolling(t *testing.T) {
	var calls int
	fake := &gitlabtest.Fake{
		GetJobFn: func(_ context.Context, _ string, jobID int) (model.JobState, error) {
			calls++
			return model.JobState{ID: jobID, Name: "compile", Status: model.StatusRunning}, nil
		},
		JobTraceFn: func(_ context.Context, _ string, _ int, offset int64) ([]byte, int64, error) {
			calls++
			return []byte("line\n"), offset + 5, nil
		},
	}
	d := newDeps()
	d.Client = fake
	v := New(d, "g/p", 42).(*View)
	nv, _ := v.Update(LoadedMsg{Key: v.key(), Graph: fixtureGraph()})
	v = nv.(*View)
	v, _ = run(v, "t")
	v.ensureTailEntry(1).doc.SetMaxBytes(12)
	fetch := v.Subscriptions()[1].Fetch

	for range 3 {
		msg, done, err := fetch(context.Background())
		if err != nil || done {
			t.Fatalf("poll before cap: done=%v err=%v", done, err)
		}
		nv, _ = v.Update(msg)
		v = nv.(*View)
	}
	e := v.tailCache[1]
	if !e.doc.Truncated() || e.doc.Bytes() != 12 || !e.truncated {
		t.Fatalf("entry after cap: truncated=%v docTrunc=%v bytes=%d", e.truncated, e.doc.Truncated(), e.doc.Bytes())
	}
	if subs := v.Subscriptions(); len(subs) != 1 || subs[0].Key != v.key() {
		t.Fatalf("Subscriptions() = %#v, want graph only", subs)
	}
	if title := tailTitle(model.Job{ID: 1, Name: "compile"}, e); strings.Contains(title, "live") {
		t.Fatalf("truncated tail title = %q", title)
	}
	beforeCalls := calls
	msg, done, err := fetch(context.Background())
	if err != nil || !done || msg != nil || calls != beforeCalls {
		t.Fatalf("post-cap fetch: msg=%#v done=%v err=%v calls=%d->%d", msg, done, err, beforeCalls, calls)
	}
	// Re-toggling tail on the same truncated job must not re-subscribe.
	v, _ = run(v, "t")
	v, _ = run(v, "t")
	if subs := v.Subscriptions(); len(subs) != 1 {
		t.Fatalf("reopened truncated tail re-subscribed: %#v", subs)
	}
}

func TestTailServerCapStopsPolling(t *testing.T) {
	fake := &gitlabtest.Fake{
		GetJobFn: func(_ context.Context, _ string, jobID int) (model.JobState, error) {
			return model.JobState{ID: jobID, Name: "compile", Status: model.StatusSuccess}, nil
		},
		JobTraceFn: func(_ context.Context, _ string, _ int, offset int64) ([]byte, int64, error) {
			return []byte("line\n"), offset + 5, gitlab.ErrTraceCapped
		},
	}
	d := newDeps()
	d.Client = fake
	v := New(d, "g/p", 42).(*View)
	nv, _ := v.Update(LoadedMsg{Key: v.key(), Graph: fixtureGraph()})
	v = nv.(*View)
	v, _ = run(v, "t")
	msg, done, err := v.Subscriptions()[1].Fetch(context.Background())
	if err != nil || done {
		t.Fatalf("capped tail fetch: done=%v err=%v", done, err)
	}
	nv, _ = v.Update(msg)
	v = nv.(*View)
	e := v.tailCache[1]
	if !e.truncated || e.doc.Bytes() != 5 || len(v.Subscriptions()) != 1 {
		t.Fatalf("truncated=%v bytes=%d subs=%d", e.truncated, e.doc.Bytes(), len(v.Subscriptions()))
	}
}

func TestTailServerCapOnRunningJobKeepsPolling(t *testing.T) {
	d := newDeps()
	d.Client = &gitlabtest.Fake{}
	v := New(d, "g/p", 42).(*View)
	nv, _ := v.Update(LoadedMsg{Key: v.key(), Graph: fixtureGraph()})
	v = nv.(*View)
	v, _ = run(v, "t")
	key := v.tailJob.Key
	nv, _ = v.Update(tailMsg{Key: key, JobID: 1, Chunk: []byte("line\n"), State: model.JobState{ID: 1, Status: model.StatusRunning}, From: 0, Next: 5, Capped: true})
	v = nv.(*View)
	if e := v.tailCache[1]; e.truncated || len(v.Subscriptions()) != 2 {
		t.Fatalf("a running job keeps its tail poll: truncated=%v subs=%d", e.truncated, len(v.Subscriptions()))
	}
}

func TestTailCacheEvictsLeastRecentlyUsedByCount(t *testing.T) {
	old := tailMaxEntries
	tailMaxEntries = 3
	t.Cleanup(func() { tailMaxEntries = old })
	d := newDeps()
	d.Client = &gitlabtest.Fake{}
	v := New(d, "g/p", 42).(*View)
	nv, _ := v.Update(LoadedMsg{Key: v.key(), Graph: fixtureGraph()})
	v = nv.(*View)
	sel, _ := v.current()
	if sel.kind != kindJob {
		t.Fatalf("fixture cursor is not on a job: %v", sel.kind)
	}
	for _, id := range []int{901, 902, 903} {
		v.ensureTailEntry(id)
	}
	v.ensureTailEntry(901) // 901 is now the most recently used
	v.ensureTailEntry(904)
	if len(v.tailCache) != 3 || v.tailCache[902] != nil || v.tailCache[901] == nil || v.tailCache[904] == nil {
		t.Fatalf("cache keys after eviction: %v", cacheIDs(v))
	}
	// The selected job's entry survives even when it is the least recently used.
	v.tailOpen = true
	v.ensureTailEntry(sel.job.ID)
	for _, id := range []int{905, 906, 907, 908} {
		v.ensureTailEntry(id)
	}
	if v.tailCache[sel.job.ID] == nil {
		t.Fatalf("selected job evicted: %v", cacheIDs(v))
	}
	if len(v.tailCache) > 3 {
		t.Fatalf("cache over the bound: %v", cacheIDs(v))
	}
}

func TestTailCacheEvictsByTotalSizeNeverTheSelected(t *testing.T) {
	old := tailMaxCost
	tailMaxCost = 20
	t.Cleanup(func() { tailMaxCost = old })
	d := newDeps()
	d.Client = &gitlabtest.Fake{}
	v := New(d, "g/p", 42).(*View)
	nv, _ := v.Update(LoadedMsg{Key: v.key(), Graph: fixtureGraph()})
	v = nv.(*View)
	sel, _ := v.current()
	v.ensureTailEntry(901).doc.Append([]byte("0123456789\n"))
	v.ensureTailEntry(902).doc.Append([]byte("0123456789\n"))
	v.ensureTailEntry(sel.job.ID).doc.Append([]byte("0123456789012345678901234\n")) // alone over the bound
	v.evictTail(sel.job.ID)
	if v.tailCache[901] != nil || v.tailCache[902] != nil || v.tailCache[sel.job.ID] == nil {
		t.Fatalf("size eviction kept %v", cacheIDs(v))
	}
}

func cacheIDs(v *View) []int {
	var ids []int
	for id := range v.tailCache {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

func tailTestView(t *testing.T) *View {
	t.Helper()
	d := newDeps()
	d.Client = &gitlabtest.Fake{}
	v := New(d, "g/p", 42).(*View)
	nv, _ := v.Update(LoadedMsg{Key: v.key(), Graph: fixtureGraph()})
	return nv.(*View)
}

func TestTailCacheCostCountsLinesOfNewlineOnlyDocs(t *testing.T) {
	old := tailMaxCost
	tailMaxCost = 1000
	t.Cleanup(func() { tailMaxCost = old })
	v := tailTestView(t)
	nl := []byte(strings.Repeat("\n", 8)) // 8 bytes, 8 lines: cheap by bytes, dear by lines
	v.ensureTailEntry(901).doc.Append(nl)
	v.ensureTailEntry(902).doc.Append(nl)
	v.evictTail(902)
	if v.tailCache[901] != nil || v.tailCache[902] == nil {
		t.Fatalf("line cost not counted: %v", cacheIDs(v))
	}
}

func TestTailCacheEvictsWhileTheSelectedJobStreams(t *testing.T) {
	old := tailMaxCost
	tailMaxCost = 400
	t.Cleanup(func() { tailMaxCost = old })
	v := tailTestView(t)
	v, _ = run(v, "t")
	sel, _ := v.current()
	v.ensureTailEntry(901).doc.Append([]byte("0123456789\n"))
	// One chunk pushes the total over the bound after ensureTailEntry has run.
	v.handleTailMsg(tailMsg{Key: v.tailJob.Key, JobID: sel.job.ID, Chunk: []byte("a\nb\nc\n"), State: model.JobState{Status: model.StatusRunning}, From: 0, Next: 6})
	if v.tailCache[901] != nil || v.tailCache[sel.job.ID] == nil || v.tailCache[sel.job.ID].doc.Bytes() != 6 {
		t.Fatalf("streaming eviction: %v", cacheIDs(v))
	}
}

func TestTailCacheKeepsTheActiveTailJob(t *testing.T) {
	old := tailMaxEntries
	tailMaxEntries = 2
	t.Cleanup(func() { tailMaxEntries = old })
	v := tailTestView(t)
	v.ensureTailEntry(777)
	v.tailJobID = 777 // the poll closure still feeds this entry
	for _, id := range []int{901, 902, 903} {
		v.ensureTailEntry(id)
	}
	if v.tailCache[777] == nil {
		t.Fatalf("active tail job evicted: %v", cacheIDs(v))
	}
}

func wantAction(t *testing.T, msgs []tea.Msg, action string) {
	t.Helper()
	if got := viewtest.ToastActions(msgs); !slices.Equal(got, []string{action}) {
		t.Fatalf("toast actions = %v, want [%s]", got, action)
	}
}

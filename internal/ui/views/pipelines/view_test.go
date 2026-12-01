package pipelines

import (
	"context"
	"errors"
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

var ansiRE = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)

func strip(s string) string { return ansiRE.ReplaceAllString(s, "") }

var fixedNow = time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)

// newFake returns a Fake that records the last ListPipelines call into *opt/*proj.
func newFake(items []model.Pipeline, proj *string, opt *gitlab.ListPipelinesOptions) *gitlabtest.Fake {
	return &gitlabtest.Fake{ListPipelinesFn: func(_ context.Context, p string, o gitlab.ListPipelinesOptions) (model.Page[model.Pipeline], error) {
		if proj != nil {
			*proj = p
		}
		if opt != nil {
			*opt = o
		}
		return model.Page[model.Pipeline]{Items: items}, nil
	}}
}

func fixtures() []model.Pipeline {
	st := func(s ...model.Status) []model.StageSummary {
		var out []model.StageSummary
		for _, x := range s {
			out = append(out, model.StageSummary{Name: string(x), Status: x})
		}
		return out
	}
	return []model.Pipeline{
		{
			ID: 1042, Status: model.StatusRunning, Ref: "main", SHA: "a1b2c3d4", Author: "aylin", Source: "push",
			Title: "feat: live pipeline list", CreatedAt: fixedNow.Add(-4 * time.Minute), Duration: 83 * time.Second,
			Stages: st(model.StatusSuccess, model.StatusRunning, model.StatusCreated),
		},
		{
			ID: 1041, Status: model.StatusFailed, Ref: "fix/very-long-branch-name-that-overflows", SHA: "e5f6a7b8", Author: "ayse", Source: "merge_request_event",
			Title: "fix: flaky test", CreatedAt: fixedNow.Add(-2 * time.Hour), Duration: 245 * time.Second,
			Stages: st(model.StatusSuccess, model.StatusFailed, model.StatusSkipped),
		},
		{
			ID: 3000001123, Status: model.StatusSuccess, Ref: "main", SHA: "c9d0e1f2", Author: "aylin", Source: "schedule",
			Title: "chore: bump deps", CreatedAt: fixedNow.Add(-26 * time.Hour), Duration: 612 * time.Second,
			Stages: st(model.StatusSuccess, model.StatusSuccess, model.StatusManual),
		},
	}
}

func newTestView() *View {
	d := ui.Deps{Client: &gitlabtest.Fake{}, Context: config.Context{Name: "t", Host: "gitlab.com"}, Project: "g/p"}
	return newView(d, func() time.Time { return fixedNow })
}

func loaded(v *View, items []model.Pipeline) *View {
	nv, _ := v.Update(LoadedMsg{Key: v.Subscriptions()[0].Key, Items: items})
	return nv.(*View)
}

func key(v *View, s string) *View {
	var m tea.KeyMsg
	switch s {
	case "esc":
		m = tea.KeyMsg{Type: tea.KeyEsc}
	default:
		m = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
	}
	nv, _ := v.Update(m)
	return nv.(*View)
}

func TestPipelinesRendersRows(t *testing.T) {
	for _, w := range []int{80, 104, 200} {
		t.Run(fmt.Sprintf("%d", w), func(t *testing.T) {
			v := loaded(newTestView(), fixtures())
			nv, _ := v.Update(ui.ResizeMsg{Width: w, Height: 23})
			got := strip(nv.(*View).View(w, 23))
			uitest.Golden(t, fmt.Sprintf("testdata/pipelines_%d.golden", w), got)
			assertColumns(t, got, w)
		})
	}
}

// assertColumns checks which optional columns the header shows at width w.
func assertColumns(t *testing.T, got string, w int) {
	t.Helper()
	header := strings.Split(got, "\n")[1]
	for col, shown := range map[string]bool{"TITLE": w >= 150, "SOURCE": w >= 104, "AUTHOR": w >= 104} {
		if strings.Contains(header, col) != shown {
			t.Errorf("width %d: column %s shown=%v, want %v", w, col, !shown, shown)
		}
	}
}

func TestPipelinesNavigation(t *testing.T) {
	v := loaded(newTestView(), fixtures())
	for _, k := range []string{"j", "j", "k"} {
		v = key(v, k)
	}
	if v.cur.Sel != 1 {
		t.Fatalf("sel = %d, want 1", v.cur.Sel)
	}
	if v = key(v, "G"); v.cur.Sel != 2 {
		t.Fatalf("G: sel = %d", v.cur.Sel)
	}
	if v = key(v, "g"); v.cur.Sel != 0 {
		t.Fatalf("g: sel = %d", v.cur.Sel)
	}
}

func TestPipelinesSearchFilters(t *testing.T) {
	v := loaded(newTestView(), fixtures())
	for _, k := range []string{"/", "m", "a", "i"} {
		v = key(v, k)
	}
	if !v.CapturingInput() {
		t.Fatal("search should capture input")
	}
	out := strip(v.View(104, 23))
	if !strings.Contains(out, "/ mai█") {
		t.Fatalf("missing search prompt:\n%s", out)
	}
	if strings.Contains(out, "fix/very") || strings.Count(out, "main") < 2 {
		t.Fatalf("filter not applied:\n%s", out)
	}
	v = key(v, "esc")
	if v.CapturingInput() || v.search.Query() != "" || len(v.visible()) != 3 {
		t.Fatalf("esc should clear: %+v", v)
	}
}

func TestPipelinesErrorState(t *testing.T) {
	v := loaded(newTestView(), fixtures())
	k := v.Subscriptions()[0].Key
	nv, _ := v.Update(poller.ErrMsg{Key: k, Err: errors.New("boom")})
	out := strip(nv.(*View).View(104, 23))
	if !strings.Contains(out, "⚠") || !strings.Contains(out, "boom") || !strings.Contains(out, "#1042") {
		t.Fatalf("error state wrong:\n%s", out)
	}
	nv, _ = nv.Update(poller.ErrMsg{Key: k, Err: errors.New("line one\nline two")})
	out = strip(nv.(*View).View(104, 23))
	if !strings.Contains(out, "⚠ line one line two") || strings.Count(out, "\n") != 22 {
		t.Fatalf("multi-line error not flattened:\n%s", out)
	}
	nv, _ = nv.Update(poller.ErrMsg{Key: "other", Err: errors.New("late")})
	if strings.Contains(strip(nv.(*View).View(104, 23)), "late") {
		t.Fatal("foreign error shown")
	}
}

func TestPipelinesEmpty(t *testing.T) {
	v := loaded(newTestView(), nil)
	if out := strip(v.View(104, 23)); !strings.Contains(out, "no pipelines yet for g/p") {
		t.Fatalf("empty state missing:\n%s", out)
	}
}

func TestPipelinesSubscriptionKey(t *testing.T) {
	var proj string
	var opt gitlab.ListPipelinesOptions
	fc := newFake(fixtures(), &proj, &opt)
	v := newView(ui.Deps{Client: fc, Context: config.Context{PollInterval: 7 * time.Second}, Project: "g/p"}, time.Now)
	jobs := v.Subscriptions()
	if len(jobs) != 1 || jobs[0].Key != "pipelines:g/p::20" || jobs[0].Interval != 7*time.Second {
		t.Fatalf("jobs = %+v", jobs)
	}
	msg, done, err := jobs[0].Fetch(context.Background())
	lm, ok := msg.(LoadedMsg)
	if err != nil || done || !ok || len(lm.Items) != 3 || lm.Key != jobs[0].Key || opt.First != 20 || proj != "g/p" {
		t.Fatalf("fetch: %v %v %v %+v", msg, done, err, opt)
	}
	// stale messages are ignored
	nv, _ := v.Update(LoadedMsg{Key: "pipelines:g/p:x", Items: fixtures()})
	if len(nv.(*View).items) != 0 {
		t.Fatal("stale LoadedMsg applied")
	}
}

func TestPipelinesKeepsSelectionAcrossReload(t *testing.T) {
	v := loaded(newTestView(), fixtures())
	v = key(v, "j")
	items := fixtures()
	items = append([]model.Pipeline{{ID: 1043, Ref: "main", Status: model.StatusPending}}, items...)
	v = loaded(v, items)
	if v.visible()[v.cur.Sel].ID != 1041 {
		t.Fatalf("selection moved to %d", v.visible()[v.cur.Sel].ID)
	}
}

func TestModule(t *testing.T) {
	m := Module()
	if m.Name != "pipelines" || m.Alias != "pl" || m.New == nil {
		t.Fatalf("%+v", m)
	}
}

func TestPipelinesClipsToHeight(t *testing.T) {
	v := loaded(newTestView(), fixtures())
	for _, h := range []int{0, 1, 6, 10, 23} {
		if n := len(strings.Split(v.View(104, h), "\n")); h > 0 && n > h {
			t.Fatalf("height %d: %d lines", h, n)
		}
	}
}

func TestPipelinesCreatedCopy(t *testing.T) {
	v := newTestView()
	if got := v.agoText(fixedNow); got != "now" {
		t.Fatalf("%q", got)
	}
	if got := v.agoText(time.Time{}); got != "-" {
		t.Fatalf("%q", got)
	}
	if got := v.agoText(fixedNow.Add(-4 * time.Minute)); got != "4m ago" {
		t.Fatalf("%q", got)
	}
}

func TestRefLabel(t *testing.T) {
	for in, want := range map[string]string{
		"refs/merge-requests/12/head": "!12",
		"refs/merge-requests/7/merge": "!7",
		"refs/merge-requests/9/train": "!9",
		"main":                        "main",
		"feat/x":                      "feat/x",
	} {
		if got := refLabel(in); got != want {
			t.Errorf("refLabel(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSourceLabel(t *testing.T) {
	for in, want := range map[string]string{
		"merge_request_event":         "mr",
		"parent_pipeline":             "parent",
		"pipeline":                    "pipeline",
		"external_pull_request_event": "pr",
		"ondemand_dast_scan":          "dast",
		"ondemand_dast_validation":    "dast",
		"push":                        "push",
		"schedule":                    "schedule",
		"web":                         "web",
		"api":                         "api",
		"trigger":                     "trigger",
		"chat":                        "chat",
		"external":                    "external",
	} {
		if got := sourceLabel(in); got != want {
			t.Errorf("sourceLabel(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPipelinesErrorBeforeFirstLoad(t *testing.T) {
	v := newTestView()
	k := v.Subscriptions()[0].Key
	nv, _ := v.Update(poller.ErrMsg{Key: k, Err: errors.New("dial tcp: boom")})
	out := strip(nv.(*View).View(104, 23))
	if !strings.Contains(out, "could not load pipelines: dial tcp: boom") || strings.Contains(out, "loading…") {
		t.Fatalf("error before load:\n%s", out)
	}
	nv, _ = nv.Update(poller.ErrMsg{Key: k, Err: &gitlab.HTTPError{StatusCode: 401, Op: "graphql"}})
	if out := strip(nv.(*View).View(104, 23)); !strings.Contains(out, "could not load pipelines: token rejected — see README.md#token") {
		t.Fatalf("401 not mapped:\n%s", out)
	}
	nv, _ = nv.Update(poller.ErrMsg{Key: k, Err: &gitlab.HTTPError{StatusCode: 429, Op: "graphql"}})
	if out := strip(nv.(*View).View(104, 23)); !strings.Contains(out, "rate limited, retrying") {
		t.Fatalf("429 not mapped:\n%s", out)
	}
}

func TestShellEscClearsAppliedFilter(t *testing.T) {
	v := newTestView()
	s := ui.NewShell(ui.Deps{Client: &gitlabtest.Fake{}, Context: config.Context{Name: "t", Host: "gitlab.com"}, Project: "g/p"},
		[]ui.Module{{Name: "pipelines", Alias: "pl", New: func(ui.Deps) ui.View { return v }}}, "pipelines", nil)
	s.Update(tea.WindowSizeMsg{Width: 104, Height: 30})
	s.Update(LoadedMsg{Key: v.Subscriptions()[0].Key, Items: fixtures()})
	for _, k := range []string{"/", "m", "a", "i", "n"} {
		s.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)})
	}
	s.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if out := strip(s.View()); !strings.Contains(out, " ref main ") {
		t.Fatalf("filter not applied:\n%s", out)
	}
	s.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if out := strip(s.View()); !strings.Contains(out, " ref all ") || !strings.Contains(out, "3 of 3 pipelines") {
		t.Fatalf("esc did not clear the filter:\n%s", out)
	}
}

func TestPipelinesEnterOpensGraph(t *testing.T) {
	items := fixtures()
	items[1].IID = 77
	v := key(loaded(newTestView(), items), "j")
	nv, cmd := v.Update(tea.KeyMsg{Type: tea.KeyEnter})
	_ = nv
	if cmd == nil {
		t.Fatal("enter returned no command")
	}
	push, ok := cmd().(ui.PushMsg)
	if !ok {
		t.Fatalf("enter returned %#v, want PushMsg", cmd())
	}
	if got := push.View.Title(); got != "#77" {
		t.Fatalf("pushed title = %q, want #77", got)
	}
}

func TestPipelinesPageSizeFollowsHeight(t *testing.T) {
	sizeKey := func(h int) poller.Key {
		v := newTestView()
		v.Update(ui.ResizeMsg{Width: 104, Height: h})
		return v.Subscriptions()[0].Key
	}
	// rows = height - chromeLines (8); size = rows rounded up to a multiple of 10, clamped to [20, 100].
	// 60 -> 52 rows -> 60; 63 -> 55 -> 60; 64 -> 56 -> 60; 70 -> 62 -> 70.
	for h, want := range map[int]string{60: "pipelines:g/p::60", 63: "pipelines:g/p::60", 70: "pipelines:g/p::70", 0: "pipelines:g/p::20", 10: "pipelines:g/p::20", 200: "pipelines:g/p::100"} {
		if got := sizeKey(h); string(got) != want {
			t.Errorf("height %d: key %q, want %q", h, got, want)
		}
	}
	v := newTestView()
	v.Update(ui.ResizeMsg{Width: 104, Height: 60})
	first := v.Subscriptions()
	v.Update(ui.ResizeMsg{Width: 104, Height: 63}) // same bucket
	again := v.Subscriptions()
	if first[0].Key != again[0].Key || &first[0] != &again[0] || &first[0] != &v.jobs[0] {
		t.Fatal("subscriptions must be built once per input set")
	}
	var opt gitlab.ListPipelinesOptions
	v.deps.Client = newFake(fixtures(), nil, &opt)
	v.jobs = nil
	jobs := v.Subscriptions()
	if _, _, err := jobs[0].Fetch(context.Background()); err != nil || opt.First != 60 || opt.After != "" {
		t.Fatalf("first=%d after=%q err=%v", opt.First, opt.After, err)
	}
}

func pagedView(t *testing.T, calls *[]string) *View {
	t.Helper()
	fc := &gitlabtest.Fake{ListPipelinesFn: func(_ context.Context, _ string, o gitlab.ListPipelinesOptions) (model.Page[model.Pipeline], error) {
		*calls = append(*calls, o.After)
		return model.Page[model.Pipeline]{Items: []model.Pipeline{{ID: 10, Ref: "old"}, {ID: 9, Ref: "old"}}, Next: ""}, nil
	}}
	v := newView(ui.Deps{Client: fc, Context: config.Context{Name: "t"}, Project: "g/p"}, func() time.Time { return fixedNow })
	nv, _ := v.Update(LoadedMsg{Key: v.Subscriptions()[0].Key, Items: []model.Pipeline{{ID: 12, Ref: "main"}, {ID: 11, Ref: "main"}}, Next: "abc"})
	return nv.(*View)
}

func TestPipelinesLoadsNextPageAtBottom(t *testing.T) {
	var calls []string
	v := pagedView(t, &calls)
	nv, cmd := v.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("k")})
	if cmd != nil || len(calls) != 0 {
		t.Fatal("no load expected away from the bottom")
	}
	nv, cmd = nv.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")})
	if cmd == nil {
		t.Fatal("expected next-page cmd on the last loaded row")
	}
	if out := strip(nv.(*View).View(104, 23)); !strings.Contains(out, "loading…") {
		t.Fatalf("missing loading line:\n%s", out)
	}
	msg := cmd()
	if len(calls) != 1 || calls[0] != "abc" {
		t.Fatalf("calls = %v", calls)
	}
	// a second key press while loading must not fire another request
	if _, c2 := nv.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("G")}); c2 != nil {
		t.Fatal("duplicate load")
	}
	nv, _ = nv.Update(msg)
	got := nv.(*View)
	if len(got.items) != 4 || got.next != "" || got.loadingMore {
		t.Fatalf("items=%d next=%q loading=%v", len(got.items), got.next, got.loadingMore)
	}
	if _, c := got.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("G")}); c != nil {
		t.Fatal("no more pages: no cmd expected")
	}
}

func TestPipelinesMergeKeepsOlderPages(t *testing.T) {
	var calls []string
	v := pagedView(t, &calls)
	nv, cmd := v.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")})
	nv, _ = nv.Update(cmd())
	v = nv.(*View)
	// poll brings a new head: 13 is new, 11 dropped off the first page, 12 stays.
	v = loaded(v, []model.Pipeline{{ID: 13}, {ID: 12}})
	var ids []int
	for _, p := range v.items {
		ids = append(ids, p.ID)
	}
	if fmt.Sprint(ids) != "[13 12 10 9]" {
		t.Fatalf("ids = %v", ids)
	}
	// a poll result for a stale key is dropped
	nv, _ = v.Update(LoadedMsg{Key: "pipelines:g/p::99", Items: []model.Pipeline{{ID: 1}}})
	if len(nv.(*View).items) != 4 {
		t.Fatal("stale page applied")
	}
}

func TestPipelinesScopeChangeResets(t *testing.T) {
	var calls []string
	v := pagedView(t, &calls)
	_, cmd := v.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")})
	if cmd == nil || !v.loadingMore {
		t.Fatal("setup: load should be in flight")
	}
	msg := cmd().(nextPageMsg)
	// a resize during the load keeps the in-flight result
	v.Update(ui.ResizeMsg{Width: 104, Height: 200})
	if !v.loadingMore {
		t.Fatal("size-only change must not reset")
	}
	// ref change resets everything
	v.refFilter = "other"
	v.Update(nil)
	if len(v.items) != 0 || v.loaded || v.loadingMore || v.next != "" {
		t.Fatalf("state not reset: %+v", v)
	}
	// result of the old scope is dropped
	v.Update(msg)
	if len(v.items) != 0 || v.loadingMore {
		t.Fatal("foreign nextPageMsg applied")
	}
}

func collectMsgs(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	msg := cmd()
	if msg == nil {
		return nil
	}
	if batch, ok := msg.(tea.BatchMsg); ok {
		var out []tea.Msg
		for _, c := range batch {
			out = append(out, collectMsgs(c)...)
		}
		return out
	}
	return []tea.Msg{msg}
}

// actionEnv is a writable pipelines view whose retry and cancel calls are recorded.
type actionEnv struct {
	t            *testing.T
	fc           *gitlabtest.Fake
	v            *View
	retriedIDs   []int
	canceledIDs  []int
	retriedProj  string
	canceledProj string
}

func newActionEnv(t *testing.T) *actionEnv {
	e := &actionEnv{t: t}
	e.fc = &gitlabtest.Fake{
		RetryPipelineFn: func(_ context.Context, project string, pipelineID int) (model.Pipeline, error) {
			e.retriedProj = project
			e.retriedIDs = append(e.retriedIDs, pipelineID)
			return model.Pipeline{ID: pipelineID, IID: 42, Status: model.StatusPending}, nil
		},
		CancelPipelineFn: func(_ context.Context, project string, pipelineID int) (model.Pipeline, error) {
			e.canceledProj = project
			e.canceledIDs = append(e.canceledIDs, pipelineID)
			return model.Pipeline{ID: pipelineID, IID: 42, Status: model.StatusCanceled}, nil
		},
	}
	items := fixtures()
	items[0].IID = 42 // running, ID 1042
	items[1].IID = 41 // failed (terminal), ID 1041
	d := ui.Deps{Client: e.fc, Context: config.Context{Name: "t", Host: "gitlab.com"}, Project: "g/p", CanWrite: true}
	e.v = loaded(newView(d, func() time.Time { return fixedNow }), items)
	return e
}

// send delivers msg to the view and returns the resulting command.
func (e *actionEnv) send(msg tea.Msg) tea.Cmd {
	nv, cmd := e.v.Update(msg)
	e.v = nv.(*View)
	return cmd
}

func (e *actionEnv) typeRune(r string) tea.Cmd {
	return e.send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(r)})
}

// toastAndRefresh returns the toast text and whether a RefreshMsg was among msgs.
func toastAndRefresh(msgs []tea.Msg) (toast string, refreshed bool) {
	for _, m := range msgs {
		switch tm := m.(type) {
		case ui.ToastMsg:
			toast = tm.Text
		case ui.RefreshMsg:
			refreshed = true
		}
	}
	return toast, refreshed
}

func (e *actionEnv) wantSingleToast(cmd tea.Cmd, text string) {
	e.t.Helper()
	msgs := collectMsgs(cmd)
	if len(msgs) != 1 || msgs[0] != (ui.ToastMsg{Text: text}) {
		e.t.Fatalf("expected toast %q, got %#v", text, msgs)
	}
}

func (e *actionEnv) checkRetryOpensModal() {
	e.t.Helper()
	// Press 'r' opens confirm modal, captures input, and does NOT call API yet.
	if cmd := e.typeRune("r"); cmd != nil {
		e.t.Fatalf("r should open confirm modal, not fire cmd: %v", collectMsgs(cmd))
	}
	if !e.v.CapturingInput() {
		e.t.Fatal("confirm modal must capture input")
	}
	if len(e.retriedIDs) != 0 {
		e.t.Fatal("RetryPipeline called before confirm")
	}
	if out := strip(e.v.View(104, 23)); !strings.Contains(out, "Retry pipeline #42 (main)?") {
		e.t.Fatalf("modal not rendered:\n%s", out)
	}
}

func (e *actionEnv) checkNCancelsModal() {
	e.t.Helper()
	// Cancel modal with 'n' aborts without API call.
	cmd := e.typeRune("n")
	if cmd != nil || e.v.CapturingInput() || len(e.retriedIDs) != 0 {
		e.t.Fatalf("n should cancel modal cleanly: capturing=%v retried=%v", e.v.CapturingInput(), e.retriedIDs)
	}
}

func (e *actionEnv) checkRetryConfirmed() {
	e.t.Helper()
	// Confirm retry with 'r' then 'y' -> calls RetryPipeline(g/p, 1042), emits toast + RefreshMsg.
	e.v = key(e.v, "r")
	cmd := e.typeRune("y")
	if e.v.CapturingInput() {
		e.t.Fatal("modal must close after confirm")
	}
	msgs := collectMsgs(cmd)
	if e.retriedProj != "g/p" || len(e.retriedIDs) != 1 || e.retriedIDs[0] != 1042 {
		e.t.Fatalf("RetryPipeline got proj=%q ids=%v", e.retriedProj, e.retriedIDs)
	}
	if toast, refreshed := toastAndRefresh(msgs); toast != "retried pipeline #42" || !refreshed {
		e.t.Fatalf("expected toast + RefreshMsg, got %#v", msgs)
	}
	wantAction(e.t, msgs, telemetry.ActionRetryPipeline)
}

func (e *actionEnv) checkCancelConfirmed() {
	e.t.Helper()
	// Cancel running pipeline #42 -> confirm with enter -> calls CancelPipeline(g/p, 1042) + toast + RefreshMsg.
	e.v = key(e.v, "c")
	if !e.v.CapturingInput() {
		e.t.Fatal("cancel modal must capture input")
	}
	msgs := collectMsgs(e.send(tea.KeyMsg{Type: tea.KeyEnter}))
	if e.canceledProj != "g/p" || len(e.canceledIDs) != 1 || e.canceledIDs[0] != 1042 {
		e.t.Fatalf("CancelPipeline got proj=%q ids=%v", e.canceledProj, e.canceledIDs)
	}
	if toast, refreshed := toastAndRefresh(msgs); toast != "canceled pipeline #42" || !refreshed {
		e.t.Fatalf("expected cancel toast + RefreshMsg, got %#v", msgs)
	}
	wantAction(e.t, msgs, telemetry.ActionCancelPipeline)
}

func (e *actionEnv) checkTerminalNotCancelable() {
	e.t.Helper()
	// Cancel terminal pipeline #41 -> refuses with toast, no modal, no API call.
	e.v = key(e.v, "j")
	cmd := e.typeRune("c")
	if e.v.CapturingInput() {
		e.t.Fatal("terminal pipeline must not open cancel modal")
	}
	e.wantSingleToast(cmd, "pipeline #41 is not cancelable")
	if len(e.canceledIDs) != 1 {
		e.t.Fatalf("CancelPipeline should not be called for terminal pipeline: %v", e.canceledIDs)
	}
}

func (e *actionEnv) checkRetryErrorToast() {
	e.t.Helper()
	// Error on RetryPipeline produces sanitised toast and no RefreshMsg.
	e.fc.RetryPipelineFn = func(context.Context, string, int) (model.Pipeline, error) {
		return model.Pipeline{}, errors.New("403 forbidden\nno access")
	}
	e.v = key(e.v, "r")
	e.wantSingleToast(e.typeRune("y"), "403 forbidden no access")
}

func TestPipelinesRetryAndCancelConfirm(t *testing.T) {
	e := newActionEnv(t)
	e.checkRetryOpensModal()
	e.checkNCancelsModal()
	e.checkRetryConfirmed()
	e.checkCancelConfirmed()
	e.checkTerminalNotCancelable()
	e.checkRetryErrorToast()
}

func TestPipelinesReadOnlyBlocksActions(t *testing.T) {
	fc := &gitlabtest.Fake{}
	d := ui.Deps{Client: fc, Context: config.Context{Name: "t", Host: "gitlab.com"}, Project: "g/p", CanWrite: false}
	v := loaded(newView(d, func() time.Time { return fixedNow }), fixtures())

	for _, k := range []string{"r", "c"} {
		nv, cmd := v.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)})
		v = nv.(*View)
		if v.CapturingInput() {
			t.Fatalf("%q opened modal in read-only mode", k)
		}
		msgs := collectMsgs(cmd)
		if len(msgs) != 1 || msgs[0] != (ui.ToastMsg{Text: "read-only token (needs api scope)"}) {
			t.Fatalf("%q in read-only mode got %#v", k, msgs)
		}
	}
	if calls := fc.CallNames(); len(calls) != 0 {
		t.Fatalf("read-only mode must not call write APIs, got %v", calls)
	}
	// Write hints are marked Disabled when CanWrite=false.
	var rDisabled, cDisabled bool
	for _, h := range v.Hints() {
		if h.Key == "r" {
			rDisabled = h.Disabled
		}
		if h.Key == "c" {
			cDisabled = h.Disabled
		}
	}
	if !rDisabled || !cDisabled {
		t.Fatalf("expected r and c hints to be Disabled in read-only mode, got %+v", v.Hints())
	}
}

// assertNHint checks the "new" hint exists and is disabled exactly when wantDisabled.
func assertNHint(t *testing.T, v *View, wantDisabled bool) {
	t.Helper()
	found := false
	for _, h := range v.Hints() {
		if h.Key != "n" || h.Label != "new" {
			continue
		}
		found = true
		if h.Disabled != wantDisabled {
			t.Fatalf("n hint disabled=%v, want %v (CanWrite=%v)", h.Disabled, wantDisabled, !wantDisabled)
		}
	}
	if !found {
		t.Fatalf("missing n hint in %+v", v.Hints())
	}
}

func pressN(t *testing.T, v *View) tea.Msg {
	t.Helper()
	_, cmd := v.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	if cmd == nil {
		t.Fatal("n returned nil cmd")
	}
	return cmd()
}

func TestPipelinesNKeyOpensFormOrReadOnlyToast(t *testing.T) {
	// Read-only mode: n returns canonical read-only toast and hint is disabled.
	ro := loaded(newTestView(), fixtures())
	assertNHint(t, ro, true)
	toast, ok := pressN(t, ro).(ui.ToastMsg)
	if !ok || !strings.Contains(toast.Text, "read-only token") {
		t.Fatalf("n in read-only mode returned %#v, want read-only ToastMsg", toast)
	}

	// Writable mode: n pushes the new pipeline form seeded with selected pipeline's ref.
	rwDeps := ui.Deps{
		Client:   &gitlabtest.Fake{},
		Context:  config.Context{Name: "t", Host: "gitlab.com"},
		Project:  "g/p",
		CanWrite: true,
	}
	rw := loaded(newView(rwDeps, func() time.Time { return fixedNow }), fixtures())
	assertNHint(t, rw, false)
	rw = key(rw, "j") // select second pipeline (ref = fix/very-long-branch-name-that-overflows)
	msg := pressN(t, rw)
	push, ok := msg.(ui.PushMsg)
	if !ok {
		t.Fatalf("n returned %#v, want ui.PushMsg", msg)
	}
	if got := push.View.Title(); got != "new pipeline" {
		t.Fatalf("pushed view title = %q, want %q", got, "new pipeline")
	}
	if out := strip(push.View.View(100, 25)); !strings.Contains(out, "fix/very-long-branch-name-that-overflows") {
		t.Fatalf("new pipeline view missing selected pipeline ref:\n%s", out)
	}
}

func TestPipelinesFilterChips(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })
	t.Cleanup(func() { _ = theme.Apply("") })

	v := loaded(newTestView(), fixtures())
	line := v.filterLine(118)
	plain := strip(line)
	for _, want := range []string{" ref all ", " status all ", " source all ", " author all ", "/ search"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("missing chip %q in %q", want, plain)
		}
	}
	if !strings.Contains(line, theme.Accent.Render("/")) {
		t.Fatalf("expected / in Accent in %q", line)
	}

	// Active filter value != "all" uses Accent bold on Selected background.
	v.search.Set("main")
	active := v.filterLine(118)
	wantVal := theme.Accent.Bold(true).Background(theme.ColorSelected).Render("main ")
	if !strings.Contains(active, wantVal) {
		t.Fatalf("active filter chip value not Accent bold on Selected\nwant %q\ngot  %q", wantVal, active)
	}

	// Render under non-default theme and verify widths 80, 118, 200 and short terminal.
	if err := theme.Apply("tech-innovation"); err != nil {
		t.Fatal(err)
	}
	for _, w := range []int{80, 118, 200} {
		out := v.View(w, 23)
		for _, l := range strings.Split(out, "\n") {
			if lw := ansi.StringWidth(l); lw > w {
				t.Fatalf("width %d: line exceeds width (%d): %q", w, lw, l)
			}
		}
	}
	short := v.View(80, 5)
	if n := len(strings.Split(short, "\n")); n > 5 {
		t.Fatalf("short terminal: %d lines > 5", n)
	}
}

func TestPipelinesSummaryCounts(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })

	items := append(fixtures(), model.Pipeline{ID: 1040, Status: model.StatusCanceled, Ref: "main"})
	v := loaded(newTestView(), items)

	var sum ui.Summarizer = v
	got := sum.Summary(80)
	plain := strip(got)
	want := "4 pipelines   ◐ 1  ✕ 1  ⊘ 1"
	if plain != want {
		t.Fatalf("Summary = %q, want %q", plain, want)
	}
	if !strings.Contains(got, theme.StatusStyle(model.StatusRunning).Render("◐ 1")) {
		t.Fatalf("running count not in Running colour: %q", got)
	}
	if !strings.Contains(got, theme.StatusStyle(model.StatusFailed).Render("✕ 1")) {
		t.Fatalf("failed count not in Fail colour: %q", got)
	}

	// Zero counts are rendered in Dim.
	vZero := loaded(newTestView(), []model.Pipeline{{ID: 1, Status: model.StatusSuccess, Ref: "main"}})
	gotZero := vZero.Summary(80)
	if strip(gotZero) != "1 pipelines   ◐ 0  ✕ 0  ⊘ 0" {
		t.Fatalf("zero Summary = %q", strip(gotZero))
	}
	if !strings.Contains(gotZero, theme.Dim.Render("◐ 0")) || !strings.Contains(gotZero, theme.Dim.Render("✕ 0")) {
		t.Fatalf("zero counts not rendered in Dim: %q", gotZero)
	}
}

func TestPipelinesNextPageSurvivesPush(t *testing.T) {
	var calls []string
	a := pagedView(t, &calls)
	shell := ui.NewShell(ui.Deps{Client: &gitlabtest.Fake{}, Context: config.Context{Name: "t"}, Project: "g/p"},
		[]ui.Module{{Name: "pipelines", New: func(ui.Deps) ui.View { return a }}}, "pipelines", nil)
	shell.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	_, cmd := shell.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")})
	if cmd == nil || !a.loadingMore {
		t.Fatal("expected a next-page request")
	}
	b := newView(ui.Deps{Client: &gitlabtest.Fake{}, Context: config.Context{Name: "t"}, Project: "g/p"}, func() time.Time { return fixedNow })
	shell.Update(ui.PushMsg{View: b})
	_, _ = shell.Update(cmd()) // the page arrives while b is on top
	shell.Update(ui.BackMsg{})
	if a.loadingMore || len(a.items) != 4 {
		t.Fatalf("loadingMore=%v items=%d, want the page merged into the buried view", a.loadingMore, len(a.items))
	}
}

func TestPipelinesNarrowWidths(t *testing.T) {
	loadedView := loaded(newTestView(), fixtures())
	unloadedView := newTestView()

	uitest.ForWidths(t, []int{1, 2, 3}, func(t *testing.T, w int) {
		for _, h := range []int{3, 20} {
			uitest.AssertFits(t, loadedView.View(w, h), w, h)
			uitest.AssertFits(t, unloadedView.View(w, h), w, h)
		}
	})
}

func TestPipelinesTrueColorSelectedRow(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })

	v := loaded(newTestView(), fixtures())
	out := v.View(80, 23)
	uitest.AssertFits(t, out, 80, 23)
	rowLine := strings.Split(out, "\n")[2]
	plain := strip(rowLine)
	for _, want := range []string{"●─◐─○", "1:23", "4m"} {
		if !strings.Contains(plain, want) {
			t.Errorf("width=80 selected row missing %q: bytes=%d plain=%q", want, len(rowLine), plain)
		}
	}
}

func TestPipelinesNKeySkipsReplacedRef(t *testing.T) {
	rwDeps := ui.Deps{
		Client:   &gitlabtest.Fake{},
		Context:  config.Context{Name: "t", Host: "gitlab.com"},
		Project:  "g/p",
		CanWrite: true,
	}
	items := []model.Pipeline{{ID: 1, Status: model.StatusSuccess, Ref: "ma\ufffdin"}}
	rw := loaded(newView(rwDeps, func() time.Time { return fixedNow }), items)
	push, ok := pressN(t, rw).(ui.PushMsg)
	if !ok {
		t.Fatalf("n did not push newpipeline view")
	}
	if out := strip(push.View.View(100, 25)); strings.Contains(out, "ma\ufffdin") || strings.ContainsRune(out, '\ufffd') {
		t.Fatalf("newpipeline view must not be seeded with a U+FFFD display ref:\n%s", out)
	}
}

func wantAction(t *testing.T, msgs []tea.Msg, action string) {
	t.Helper()
	if got := viewtest.ToastActions(msgs); !slices.Equal(got, []string{action}) {
		t.Fatalf("toast actions = %v, want [%s]", got, action)
	}
}

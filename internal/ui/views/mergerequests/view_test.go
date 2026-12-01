package mergerequests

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

var fixedNow = time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

func stages(s ...model.Status) []model.StageSummary {
	var out []model.StageSummary
	for _, x := range s {
		out = append(out, model.StageSummary{Name: string(x), Status: x})
	}
	return out
}

func fixtures() []model.MergeRequest {
	return []model.MergeRequest{
		{
			IID: 52, Title: "feat(cart): group the items of one seller in it", Author: "mert",
			Source: "46-cart-seller", Target: "main", ApprovalsGiven: 1, ApprovalsNeeded: 2,
			MergeStatus: "mergeable", Additions: 410, Deletions: 20, Files: 9,
			Labels:    []string{"team::platform", "area::gitlab", "type::chore"},
			UpdatedAt: fixedNow.Add(-4 * time.Minute),
			Pipeline: &model.Pipeline{
				ID: 3000000664, IID: 132, Status: model.StatusSuccess,
				Stages: stages(model.StatusSuccess, model.StatusSuccess, model.StatusSuccess),
			},
		},
		{
			IID: 51, ApprovedBy: []string{"alice", "bob", "carol", "dave", "erin-with-a-long-name", "frank"},
			Title: "Draft: docs: describe the returns process", Author: "mert", Draft: true,
			Source: "44-returns-docs", Target: "main", MergeStatus: "draft_status",
			Additions: 6, Deletions: 5, Files: 2, Labels: []string{"area::docs"},
			UpdatedAt: fixedNow.Add(-2 * time.Hour),
		},
		{
			IID: 50, Title: "feat(ui): a very long merge request title that has to be truncated somewhere", Author: "ayse",
			Source: "feature/very-long-branch-name-that-overflows", Target: "main", ApprovalsNeeded: 1,
			MergeStatus: "ci_still_running", UpdatedAt: fixedNow.Add(-26 * time.Hour),
			Pipeline: &model.Pipeline{
				ID: 2, IID: 7, Status: model.StatusRunning,
				Stages: stages(model.StatusSuccess, model.StatusRunning, model.StatusCreated),
			},
		},
		{
			IID: 49, Title: "fix: flaky test", Author: "bob", Source: "fix/flaky", Target: "main",
			MergeStatus: "ci_must_pass", UpdatedAt: fixedNow.Add(-3 * time.Hour),
			Pipeline: &model.Pipeline{
				ID: 3, IID: 8, Status: model.StatusFailed,
				Stages: stages(model.StatusSuccess, model.StatusFailed),
			},
		},
		{
			IID: 48, Title: "refactor: pull out helpers", Author: "carol", Source: "refactor/helpers", Target: "main",
			MergeStatus: "discussions_not_resolved", UnresolvedThreads: 3, UpdatedAt: fixedNow.Add(-50 * time.Hour),
		},
		{
			IID: 47, Title: "fix: merge conflict", Author: "dave", Source: "fix/conflict", Target: "main",
			MergeStatus: "conflict", UpdatedAt: fixedNow.Add(-72 * time.Hour),
		},
	}
}

func deps(f *gitlabtest.Fake, canWrite bool) ui.Deps {
	return ui.Deps{Client: f, Context: config.Context{Name: "t", Host: "gitlab.com"}, Project: "g/p", CanWrite: canWrite}
}

func newTestView(f *gitlabtest.Fake, canWrite bool) *View {
	return newView(deps(f, canWrite), func() time.Time { return fixedNow })
}

func loaded(v *View, items []model.MergeRequest) *View {
	nv, _ := v.Update(LoadedMsg{Key: v.Subscriptions()[0].Key, Items: items})
	return nv.(*View)
}

func key(v *View, s string) (*View, tea.Cmd) {
	nv, cmd := v.Update(uitest.Key(s))
	return nv.(*View), cmd
}

func press(v *View, keys ...string) *View {
	for _, k := range keys {
		v, _ = key(v, k)
	}
	return v
}

func toasts(cmd tea.Cmd) []string {
	var out []string
	for _, m := range uitest.Msgs(cmd) {
		if t, ok := m.(ui.ToastMsg); ok {
			out = append(out, t.Text)
		}
	}
	return out
}

func sized(v *View, w, h int) *View {
	nv, _ := v.Update(ui.ResizeMsg{Width: w, Height: h})
	return nv.(*View)
}

func TestMRRendersColumns(t *testing.T) {
	v := sized(loaded(newTestView(&gitlabtest.Fake{}, true), fixtures()), 118, 24)
	got := uitest.Strip(v.View(118, 24))
	uitest.Golden(t, "testdata/mr_118.golden", got)
	header := strings.Split(got, "\n")[1]
	for _, col := range []string{"MR", "TITLE", "AUTHOR", "SOURCE", "PIPELINE", "APPROVALS", "MERGE", "AGE"} {
		if !strings.Contains(header, col) {
			t.Errorf("header misses %s: %q", col, header)
		}
	}
	for _, s := range []string{"!52", "●○ 1/2", "✓ mergeable", "◐ ci running", "✕ ci failed", "○ 3 threads", "✕ conflict", "⊘ draft"} {
		if !strings.Contains(got, s) {
			t.Errorf("render misses %q", s)
		}
	}
}

func TestMRWidths(t *testing.T) {
	for _, w := range []int{80, 118, 200} {
		for _, h := range []int{24, 10, 5} {
			t.Run(fmt.Sprintf("%dx%d", w, h), func(t *testing.T) {
				v := sized(loaded(newTestView(&gitlabtest.Fake{}, true), fixtures()), w, h)
				v = press(v, "j", "j", "j")
				uitest.AssertFits(t, v.View(w, h), w, h)
			})
		}
	}
}

func TestMRLongQueryFits(t *testing.T) {
	v := sized(loaded(newTestView(&gitlabtest.Fake{}, true), fixtures()), 80, 24)
	v = press(v, "/")
	v.query = strings.Repeat("q", 200)
	uitest.AssertFits(t, v.View(80, 24), 80, 24)
}

func TestMROverlayFits(t *testing.T) {
	v := sized(loaded(newTestView(&gitlabtest.Fake{}, true), fixtures()), 80, 24)
	v = press(v, "m")
	uitest.AssertFits(t, v.View(80, 24), 80, 24)
}

func TestMRTheme(t *testing.T) {
	t.Cleanup(func() { _ = theme.Apply("") })
	if err := theme.Apply("tech-innovation"); err != nil {
		t.Fatal(err)
	}
	for _, w := range []int{80, 118, 200} {
		v := sized(loaded(newTestView(&gitlabtest.Fake{}, true), fixtures()), w, 24)
		out := v.View(w, 24)
		if !strings.Contains(uitest.Strip(out), "!52") {
			t.Fatalf("theme render misses rows:\n%s", uitest.Strip(out))
		}
		uitest.AssertFits(t, out, w, 24)
	}
}

func TestMRSummary(t *testing.T) {
	v := loaded(newTestView(&gitlabtest.Fake{}, true), fixtures())
	got := uitest.Strip(v.Summary(80))
	if want := "6 open   ✓ 1  ◐ 1  ✕ 2  ◌ 1"; got != want {
		t.Fatalf("summary = %q, want %q", got, want)
	}
	if !strings.Contains(v.Summary(80), theme.OK.Render("✓ 1")) {
		t.Error("mergeable count not in OK colour")
	}
	if s := newTestView(&gitlabtest.Fake{}, true).Summary(80); s != "" {
		t.Errorf("summary before load = %q", s)
	}
	if ansi.StringWidth(v.Summary(10)) > 10 {
		t.Error("summary exceeds width")
	}
}

func TestMRStateChipCycles(t *testing.T) {
	var opts []gitlab.ListMergeRequestsOptions
	f := &gitlabtest.Fake{ListMergeRequestsFn: func(_ context.Context, _ string, o gitlab.ListMergeRequestsOptions) (model.Page[model.MergeRequest], error) {
		opts = append(opts, o)
		return model.Page[model.MergeRequest]{}, nil
	}}
	v := sized(loaded(newTestView(f, true), fixtures()), 118, 24)
	fetchState := func() string {
		opts = nil
		msg, _, err := v.Subscriptions()[0].Fetch(context.Background())
		if err != nil || msg == nil {
			t.Fatalf("fetch: %v", err)
		}
		return opts[0].State
	}
	if !strings.Contains(uitest.Strip(v.View(118, 24)), "state open") {
		t.Fatal("default chip is not `state open`")
	}
	if !strings.Contains(v.View(118, 24), theme.Accent.Bold(true).Background(theme.ColorSelected).Render("open ")) {
		t.Error("open chip is not accented")
	}
	if got := fetchState(); got != "open" {
		t.Fatalf("state = %q", got)
	}
	want := []string{"merged", "closed", "all", "open"}
	for _, w := range want {
		v = press(v, "S")
		if got := fetchState(); got != w {
			t.Fatalf("after S: state = %q, want %q", got, w)
		}
		if !strings.Contains(uitest.Strip(v.View(118, 24)), "state "+w) {
			t.Errorf("chip does not show %s", w)
		}
	}
	// a change of state drops the loaded rows (different key)
	v = press(v, "S")
	if v.loaded || len(v.items) != 0 {
		t.Error("rows survived a state change")
	}
}

func TestMRFilterPrompts(t *testing.T) {
	var opts []gitlab.ListMergeRequestsOptions
	f := &gitlabtest.Fake{ListMergeRequestsFn: func(_ context.Context, _ string, o gitlab.ListMergeRequestsOptions) (model.Page[model.MergeRequest], error) {
		opts = append(opts, o)
		return model.Page[model.MergeRequest]{}, nil
	}}
	v := loaded(newTestView(f, true), fixtures())
	v = press(v, "A", "a", "y", "s", "e", "enter", "V", "b", "o", "b", "enter", "L", "t", "y", "p", "e", "enter")
	if _, _, err := v.Subscriptions()[0].Fetch(context.Background()); err != nil {
		t.Fatal(err)
	}
	o := opts[0]
	if o.Author != "ayse" || o.Reviewer != "bob" || o.Label != "type" {
		t.Fatalf("opts = %+v", o)
	}
	out := uitest.Strip(sized(v, 118, 24).View(118, 24))
	for _, s := range []string{"author ayse", "reviewer bob", "label type"} {
		if !strings.Contains(out, s) {
			t.Errorf("chips miss %q:\n%s", s, out)
		}
	}
	// esc cancels a prompt without changing the filter
	v = press(v, "A", "x", "esc")
	if v.author != "ayse" || v.CapturingInput() {
		t.Errorf("esc kept prompt open or changed author: %q", v.author)
	}
}

func TestMRSearchFiltersRows(t *testing.T) {
	v := loaded(newTestView(&gitlabtest.Fake{}, true), fixtures())
	v = press(v, "/", "f", "l", "a", "k", "y")
	if !v.CapturingInput() {
		t.Fatal("search must capture input")
	}
	v = press(v, "enter")
	if got := v.visible(); len(got) != 1 || got[0].IID != 49 {
		t.Fatalf("visible = %+v", got)
	}
}

func TestMREnterOpensPipeline(t *testing.T) {
	v := loaded(newTestView(&gitlabtest.Fake{}, true), fixtures())
	_, cmd := key(v, "enter")
	ms := uitest.Msgs(cmd)
	if len(ms) != 1 {
		t.Fatalf("msgs = %v", ms)
	}
	push, ok := ms[0].(ui.PushMsg)
	if !ok {
		t.Fatalf("msg = %T", ms[0])
	}
	if got := push.View.Title(); got != "#132" {
		t.Fatalf("pushed view title = %q, want #132", got)
	}
	// MR 51 has no pipeline
	v = press(v, "j")
	_, cmd = key(v, "enter")
	if got := toasts(cmd); len(got) != 1 || got[0] != "no pipeline" {
		t.Fatalf("toasts = %v", got)
	}
}

func TestMRApproveConfirm(t *testing.T) {
	f := &gitlabtest.Fake{}
	v := loaded(newTestView(f, true), fixtures())
	v, cmd := key(v, "a")
	if cmd != nil || !v.CapturingInput() {
		t.Fatal("a must open a confirm modal without acting")
	}
	if !strings.Contains(uitest.Strip(v.View(100, 24)), "Approve") {
		t.Fatal("modal does not say Approve")
	}
	if len(f.CallNames()) != 0 {
		t.Fatalf("API called before confirm: %v", f.CallNames())
	}
	// cancel does nothing
	v, _ = key(v, "n")
	if v.CapturingInput() || len(f.CallNames()) != 0 {
		t.Fatal("cancel must close the modal without calls")
	}
	v, _ = key(v, "a")
	v, cmd = key(v, "y")
	ms := uitest.Msgs(cmd)
	if got := f.CallNames(); len(got) != 1 || got[0] != "ApproveMergeRequest" {
		t.Fatalf("calls = %v", got)
	}
	if !hasToast(ms, "approved !52") || !hasMsg[ui.RefreshMsg](ms) {
		t.Fatalf("msgs = %v", ms)
	}
	wantAction(t, ms, telemetry.ActionMergeRequest)
	for _, m := range ms {
		nv, _ := v.Update(m)
		v = nv.(*View)
	}
	// the next `a` on the same MR offers to withdraw the approval
	v, _ = key(v, "a")
	if !strings.Contains(uitest.Strip(v.View(100, 24)), "Unapprove") {
		t.Fatal("second a must offer Unapprove")
	}
	_, cmd = key(v, "y")
	uitest.Msgs(cmd)
	if got := f.CallNames(); got[len(got)-1] != "UnapproveMergeRequest" {
		t.Fatalf("calls = %v", got)
	}
}

func TestMRApproveFailureNeverClaimsSuccess(t *testing.T) {
	f := &gitlabtest.Fake{ApproveMergeRequestFn: func(context.Context, string, int) error { return errors.New("boom") }}
	w := loaded(newTestView(f, true), fixtures())
	w, _ = key(w, "a")
	_, cmd := key(w, "y")
	if got := toasts(cmd); len(got) != 1 || got[0] != "boom" {
		t.Fatalf("toasts = %v", got)
	}
}

// hasToast reports a toast containing text among ms.
func hasToast(ms []tea.Msg, text string) bool {
	for _, m := range ms {
		if tm, ok := m.(ui.ToastMsg); ok && strings.Contains(tm.Text, text) {
			return true
		}
	}
	return false
}

// hasMsg reports a message of type T among ms.
func hasMsg[T tea.Msg](ms []tea.Msg) bool {
	for _, m := range ms {
		if _, ok := m.(T); ok {
			return true
		}
	}
	return false
}

func TestMRMergeFormOptions(t *testing.T) {
	var got gitlab.MergeOptions
	var gotIID int
	f := &gitlabtest.Fake{MergeMergeRequestFn: func(_ context.Context, _ string, iid int, o gitlab.MergeOptions) error {
		got, gotIID = o, iid
		return nil
	}}
	v := loaded(newTestView(f, true), fixtures())
	v, _ = key(v, "m")
	if !v.CapturingInput() {
		t.Fatal("m must open the merge form")
	}
	out := uitest.Strip(v.View(100, 24))
	for _, s := range []string{"squash", "delete source branch", "when pipeline succeeds"} {
		if !strings.Contains(out, s) {
			t.Errorf("form misses %q", s)
		}
	}
	// squash on, delete source branch off, when pipeline succeeds on
	v = press(v, "space", "tab", "tab", "space", "ctrl+s")
	if len(f.CallNames()) != 0 {
		t.Fatalf("merge fired before confirm: %v", f.CallNames())
	}
	if !strings.Contains(uitest.Strip(v.View(100, 24)), "Merge !52") {
		t.Fatalf("no confirm after the form:\n%s", uitest.Strip(v.View(100, 24)))
	}
	_, cmd := key(v, "y")
	uitest.Msgs(cmd)
	if gotIID != 52 || !got.Squash || got.RemoveSourceBranch || !got.WhenPipelineSucceeds {
		t.Fatalf("iid=%d opts=%+v", gotIID, got)
	}
	// esc on the form sends nothing
	f2 := &gitlabtest.Fake{}
	w := loaded(newTestView(f2, true), fixtures())
	w = press(w, "m", "esc")
	if w.CapturingInput() || len(f2.CallNames()) != 0 {
		t.Fatal("esc must close the form silently")
	}
}

func TestMRMergeNotMergeableToast(t *testing.T) {
	f := &gitlabtest.Fake{MergeMergeRequestFn: func(context.Context, string, int, gitlab.MergeOptions) error {
		return errors.New("not mergeable: pipeline must succeed")
	}}
	v := loaded(newTestView(f, true), fixtures())
	v = press(v, "m", "ctrl+s")
	_, cmd := key(v, "y")
	got := toasts(cmd)
	if len(got) != 1 || got[0] != "not mergeable: pipeline must succeed" {
		t.Fatalf("toasts = %v", got)
	}
	for _, m := range uitest.Msgs(cmd) {
		if _, ok := m.(ui.RefreshMsg); ok {
			t.Error("a failed merge must not refresh as if it had worked")
		}
	}
}

func TestMRRebaseAndDraft(t *testing.T) {
	var draft []bool
	f := &gitlabtest.Fake{SetMergeRequestDraftFn: func(_ context.Context, _ string, _ int, d bool) error {
		draft = append(draft, d)
		return nil
	}}
	v := loaded(newTestView(f, true), fixtures())
	v = press(v, "b")
	_, cmd := key(v, "y")
	if got := toasts(cmd); len(got) != 1 || !strings.Contains(got[0], "rebase") {
		t.Fatalf("toasts = %v", got)
	}
	v = loaded(newTestView(f, true), fixtures())
	v = press(v, "d")
	_, cmd = key(v, "y")
	uitest.Msgs(cmd)
	v = press(loaded(newTestView(f, true), fixtures()), "j", "d")
	_, cmd = key(v, "y")
	uitest.Msgs(cmd)
	if len(draft) != 2 || !draft[0] || draft[1] {
		t.Fatalf("draft calls = %v, want [true false]", draft)
	}
	calls := f.CallNames()
	if calls[0] != "RebaseMergeRequest" {
		t.Fatalf("calls = %v", calls)
	}
}

func TestMRReadOnlyBlocksWrites(t *testing.T) {
	f := &gitlabtest.Fake{}
	v := loaded(newTestView(f, false), fixtures())
	for _, k := range []string{"a", "u", "m", "b", "d"} {
		nv, cmd := key(v, k)
		if nv.CapturingInput() {
			t.Fatalf("%s opened a modal on a read-only token", k)
		}
		if got := toasts(cmd); len(got) != 1 || got[0] != "read-only token (needs api scope)" {
			t.Fatalf("%s: toasts = %v", k, got)
		}
	}
	if len(f.CallNames()) != 0 {
		t.Fatalf("write endpoints called: %v", f.CallNames())
	}
	for _, h := range v.Hints() {
		if (h.Key == "a" || h.Key == "m" || h.Key == "b" || h.Key == "d") && !h.Disabled {
			t.Errorf("hint %s should be disabled", h.Key)
		}
	}
}

func TestMRPollsAt15s(t *testing.T) {
	v := newTestView(&gitlabtest.Fake{}, true)
	jobs := v.Subscriptions()
	if len(jobs) != 1 || jobs[0].Interval != 15*time.Second {
		t.Fatalf("jobs = %+v", jobs)
	}
	if again := v.Subscriptions(); again[0].Key != jobs[0].Key {
		t.Error("key must be stable between calls")
	}
	// stale results are dropped
	nv, _ := v.Update(LoadedMsg{Key: "mrs:other", Items: fixtures()})
	if nv.(*View).loaded {
		t.Error("stale key applied")
	}
}

func TestMRSelectionSurvivesPoll(t *testing.T) {
	v := loaded(newTestView(&gitlabtest.Fake{}, true), fixtures())
	v = press(v, "j", "j")
	items := fixtures()
	items = append([]model.MergeRequest{{IID: 99, Title: "new"}}, items...)
	v = loaded(v, items)
	if v.visible()[v.cur.Sel].IID != 50 {
		t.Fatalf("selection moved to !%d", v.visible()[v.cur.Sel].IID)
	}
}

func TestMRUReadOnlyHintDisabled(t *testing.T) {
	var hint *ui.Hint
	for _, h := range newTestView(&gitlabtest.Fake{}, false).Hints() {
		if h.Key == "u" {
			hint = &h
		}
	}
	if hint == nil || !hint.Disabled {
		t.Fatalf("u hint = %+v, want disabled when read-only", hint)
	}
}

func TestMRApproveToggleFromServerState(t *testing.T) {
	mrs := fixtures()
	mrs[0].ApprovedByMe = true
	f := &gitlabtest.Fake{}
	v := loaded(newTestView(f, true), mrs)
	v, _ = key(v, "a")
	if !strings.Contains(uitest.Strip(v.View(100, 24)), "Unapprove") {
		t.Fatal("a on an MR the user approved must offer Unapprove")
	}
	_, cmd := key(v, "y")
	uitest.Msgs(cmd)
	if got := f.CallNames(); len(got) != 1 || got[0] != "UnapproveMergeRequest" {
		t.Fatalf("calls = %v", got)
	}
}

func TestMRDetailShowsApprovers(t *testing.T) {
	mrs := fixtures()
	mrs[0].ApprovedBy = []string{"alice", "bob"}
	v := loaded(newTestView(&gitlabtest.Fake{}, true), mrs)
	if out := uitest.Strip(v.View(120, 30)); !strings.Contains(out, "alice, bob") {
		t.Fatalf("detail misses approver names:\n%s", out)
	}
}

func TestMRMergeFormSeededFromProject(t *testing.T) {
	mrs := fixtures()
	mrs[0].SquashOnMerge, mrs[0].RemoveSourceBranch = true, true
	v := loaded(newTestView(&gitlabtest.Fake{}, true), mrs)
	v, _ = key(v, "m")
	vals, _, _ := v.mergeForm.Values()
	if vals[fieldSquash] != true || vals[fieldDelete] != true {
		t.Fatalf("form values = %v, want squash and delete seeded on", vals)
	}

	// a squash the project enforces is not offered and is sent as set
	mrs[0].SquashReadOnly = true
	var got gitlab.MergeOptions
	f := &gitlabtest.Fake{MergeMergeRequestFn: func(_ context.Context, _ string, _ int, o gitlab.MergeOptions) error { got = o; return nil }}
	w := loaded(newTestView(f, true), mrs)
	w, _ = key(w, "m")
	if _, ok := w.mergeForm.FieldValue(fieldSquash); ok {
		t.Fatal("read-only squash must not be an editable field")
	}
	w = press(w, "ctrl+s")
	_, cmd := key(w, "y")
	uitest.Msgs(cmd)
	if !got.Squash {
		t.Fatalf("opts = %+v, want squash forced by the project", got)
	}
}

func TestMRMergeWhenPipelineSucceedsDefaults(t *testing.T) {
	mrs := fixtures()
	mrs[0].Pipeline.Status = model.StatusManual
	v := loaded(newTestView(&gitlabtest.Fake{}, true), mrs)
	v, _ = key(v, "m")
	if val, _ := v.mergeForm.FieldValue(fieldWhen); val != "" {
		t.Fatalf("unexpected value %q", val)
	}
	if vals, _, _ := v.mergeForm.Values(); vals[fieldWhen] != false {
		t.Fatal("manual pipeline must not default to merge-when-succeeds")
	}
	// running pipeline: default on, and the toast says it waits
	f := &gitlabtest.Fake{}
	w := loaded(newTestView(f, true), fixtures())
	w = press(w, "j", "j", "m", "ctrl+s")
	_, cmd := key(w, "y")
	if got := toasts(cmd); len(got) != 1 || got[0] != "!50 will merge when the pipeline succeeds" {
		t.Fatalf("toasts = %v", got)
	}
}

func TestMREmptyStatesAndPromptRestore(t *testing.T) {
	v := sized(loaded(newTestView(&gitlabtest.Fake{}, true), nil), 30, 12)
	if l := strings.Split(v.View(30, 12), "\n")[2]; ansi.StringWidth(l) > 30 {
		t.Fatalf("empty-state line too wide: %q", l)
	}
	v = loaded(newTestView(&gitlabtest.Fake{}, true), fixtures())
	v = press(v, "/", "b", "o", "b", "enter")
	v = sized(v, 30, 12)
	if l := strings.Split(v.View(30, 12), "\n")[2]; ansi.StringWidth(l) > 30 {
		t.Fatalf("no-match line too wide: %q", l)
	}
	v = press(v, "/", "x", "esc")
	if v.query != "bob" {
		t.Fatalf("esc must restore the query, got %q", v.query)
	}
}

func TestMRPipelineNeedsIID(t *testing.T) {
	mrs := fixtures()
	mrs[0].Pipeline.IID = 0
	v := loaded(newTestView(&gitlabtest.Fake{}, true), mrs)
	_, cmd := key(v, "enter")
	if got := toasts(cmd); len(got) != 1 || got[0] != "no pipeline" {
		t.Fatalf("toasts = %v", got)
	}
}

func TestMRSummaryMoreAndScope(t *testing.T) {
	v := loaded(newTestView(&gitlabtest.Fake{}, true), fixtures())
	v.more = true
	if got := uitest.Strip(v.Summary(80)); !strings.HasPrefix(got, "6+ open") {
		t.Fatalf("summary = %q", got)
	}
	// an approval result from another context must not mark this one
	v.Update(approvedMsg{Scope: "other\x00g/p", IID: 52, Approved: true})
	if v.approvedByMe[52] {
		t.Fatal("foreign-scope result applied")
	}
	v.Update(approvedMsg{Scope: v.scope(), IID: 52, Approved: true})
	if !v.approvedByMe[52] {
		t.Fatal("own-scope result dropped")
	}
}

func TestMROverrideSurvivesPollUntilServerAgrees(t *testing.T) {
	v := loaded(newTestView(&gitlabtest.Fake{}, true), fixtures())
	v.Update(approvedMsg{Scope: v.scope(), IID: 52, Approved: true})
	v.Update(LoadedMsg{Key: v.key(), Items: fixtures()}) // server does not say yet
	if !v.approvedByMe[52] {
		t.Fatal("override dropped by a poll that disagrees")
	}
	agree := fixtures()
	agree[0].ApprovedByMe = true
	v.Update(LoadedMsg{Key: v.key(), Items: agree})
	if _, ok := v.approvedByMe[52]; ok {
		t.Fatal("override kept after the server agreed")
	}
}

func TestMRMergeFormTitleStatesEnforcedSquash(t *testing.T) {
	mrs := fixtures()
	mrs[0].SquashReadOnly, mrs[0].SquashOnMerge = true, true
	v := loaded(newTestView(&gitlabtest.Fake{}, true), mrs)
	v, _ = key(v, "m")
	if out := uitest.Strip(v.View(100, 24)); !strings.Contains(out, "squash yes (project)") {
		t.Fatalf("title misses enforced squash:\n%s", out)
	}
}

func TestMRDetailManyApproversFitsWidth(t *testing.T) {
	uitest.ForWidths(t, []int{80, 118, 200}, func(t *testing.T, w int) {
		v := sized(loaded(newTestView(&gitlabtest.Fake{}, true), fixtures()), w, 30)
		v = press(v, "j") // !51 has six approvers
		out := v.View(w, 30)
		uitest.AssertFits(t, out, w, 30)
		if !strings.Contains(uitest.Strip(out), "alice") {
			t.Fatalf("detail misses the first approver:\n%s", uitest.Strip(out))
		}
	})
}

func noBg(s lipgloss.Style) lipgloss.Style { return s }

func TestMRApprovalCellUnknownNeeded(t *testing.T) {
	cases := []struct {
		name          string
		given, needed int
		want          string
	}{
		{"unknown needed with approvals", 2, -1, "●● 2"},
		{"unknown needed with zero approvals", 0, -1, "-"},
		{"explicit zero needed with approvals", 2, 0, "●● 2/0"},
		{"explicit zero needed with zero approvals", 0, 0, "-"},
		{"known needed with partial approvals", 1, 2, "●○ 1/2"},
		{"approvals above required keep the count", 3, 1, "●●● 3/1"},
		{"negative given is treated as none", -1, -1, "-"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := uitest.Strip(approvalCell(tc.given, tc.needed, noBg)); got != tc.want {
				t.Fatalf("approvalCell(%d, %d) = %q, want %q", tc.given, tc.needed, got, tc.want)
			}
		})
	}
	if got := approvalCell(0, -1, noBg); got != theme.Dim.Render("-") {
		t.Fatalf("approvalCell(0, -1) = %q, want Dim -", got)
	}
}

func ceMR() model.MergeRequest {
	return model.MergeRequest{
		IID: 60, Title: "CE merge request", Author: "alice", Source: "feat/ce", Target: "main",
		ApprovalsGiven: 2, ApprovalsNeeded: -1, ApprovedBy: []string{"alice", "bob"},
		UpdatedAt: fixedNow.Add(-5 * time.Minute),
	}
}

func TestMREmptyMergeStatusHelpers(t *testing.T) {
	mr := ceMR()
	if got := blockedBy(mr); got != "" {
		t.Fatalf("blockedBy(empty MergeStatus) = %q, want empty", got)
	}
	if got := mergeLabel(mr); got != "-" {
		t.Fatalf("mergeLabel(empty MergeStatus) = %q, want -", got)
	}
	if got := classify(mr).style().Render("-"); got != theme.Dim.Render("-") {
		t.Fatalf("empty MergeStatus style rendered %q, want Dim %q", got, theme.Dim.Render("-"))
	}
}

func TestMREmptyMergeStatusRow(t *testing.T) {
	v := sized(loaded(newTestView(&gitlabtest.Fake{}, true), []model.MergeRequest{ceMR()}), 118, 24)
	raw := v.View(118, 24)
	plain := uitest.Strip(raw)
	if !strings.Contains(plain, "●● 2 ") {
		t.Fatalf("row must show '●● 2' without /0:\n%s", plain)
	}
	for _, bad := range []string{"2/0", "2/-1", "unknown", "ready to merge"} {
		if strings.Contains(plain, bad) {
			t.Fatalf("row must not show %q:\n%s", bad, plain)
		}
	}
	var rowLine string
	for _, l := range strings.Split(raw, "\n") {
		if p := uitest.Strip(l); strings.Contains(p, "CE merge request") && strings.Contains(p, "●● 2") {
			rowLine = l
			break
		}
	}
	if rowLine == "" || !strings.Contains(rowLine, theme.Dim.Render("-")) {
		t.Fatalf("MERGE cell must render a Dim -, row %q", rowLine)
	}
}

func TestMRMergeStatusLabels(t *testing.T) {
	for _, tc := range []struct {
		name    string
		mr      model.MergeRequest
		label   string
		blocked string
	}{
		{"draft with empty status stays draft", model.MergeRequest{IID: 61, Draft: true}, "⊘ draft", "draft"},
		{"other status humanizes", model.MergeRequest{IID: 62, MergeStatus: "not_approved"}, "○ not approved", "not approved"},
		{"new status is humanized, not dash", model.MergeRequest{MergeStatus: "some_new_status"}, "○ some new status", "some new status"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := mergeLabel(tc.mr); got != tc.label {
				t.Fatalf("mergeLabel = %q, want %q", got, tc.label)
			}
			if got := blockedBy(tc.mr); got != tc.blocked {
				t.Fatalf("blockedBy = %q, want %q", got, tc.blocked)
			}
		})
	}
}

func TestMRAbsentFieldsListAndDetailFit(t *testing.T) {
	uitest.ForWidths(t, []int{80, 118, 200}, func(t *testing.T, w int) {
		v := sized(loaded(newTestView(&gitlabtest.Fake{}, true), []model.MergeRequest{ceMR()}), w, 24)
		out := v.View(w, 24)
		uitest.AssertFits(t, out, w, 24)
		plain := uitest.Strip(out)
		for _, bad := range []string{"2/-1", "2/0", "unknown", "ready to merge", "blocked by"} {
			if strings.Contains(plain, bad) {
				t.Fatalf("absent fields leaked %q:\n%s", bad, plain)
			}
		}
	})
}

func TestMRActionsWorkWithSentinel(t *testing.T) {
	mr := ceMR()
	f := &gitlabtest.Fake{}
	v := loaded(newTestView(f, true), []model.MergeRequest{mr})
	v = press(v, "a")
	_, cmd := key(v, "y")
	_ = uitest.Msgs(cmd)
	if got := f.CallNames(); len(got) != 1 || got[0] != "ApproveMergeRequest" {
		t.Fatalf("calls = %v", got)
	}
	v = loaded(newTestView(f, true), []model.MergeRequest{mr})
	v = press(v, "m", "ctrl+s")
	_, cmd = key(v, "y")
	_ = uitest.Msgs(cmd)
	if got := f.CallNames(); len(got) != 2 || got[1] != "MergeMergeRequest" {
		t.Fatalf("calls = %v", got)
	}
}

func TestMRSummaryDoesNotCountUnknownAsReady(t *testing.T) {
	v := sized(loaded(newTestView(&gitlabtest.Fake{}, true), []model.MergeRequest{ceMR()}), 118, 24)
	if s := uitest.Strip(v.Summary(118)); strings.Contains(s, "✓ 1") {
		t.Fatalf("summary counts unknown as ready: %q", s)
	}
}

func TestMRLoadErrorRenders(t *testing.T) {
	v := sized(newTestView(&gitlabtest.Fake{}, true), 118, 24)
	v.Subscriptions()
	nv, _ := v.Update(poller.ErrMsg{Key: v.key(), Err: errors.New("boom")})
	out := uitest.Strip(nv.(*View).View(118, 24))
	if !strings.Contains(out, "could not load merge requests: boom") || strings.Contains(out, "loading…") {
		t.Fatalf("missing error line:\n%s", out)
	}
}

func TestMRNarrowWidths(t *testing.T) {
	loadedView := newTestView(&gitlabtest.Fake{}, true)
	nv, _ := loadedView.Update(LoadedMsg{Key: loadedView.Subscriptions()[0].Key, Items: fixtures(), More: true})
	loadedView = nv.(*View)
	unloadedView := newTestView(&gitlabtest.Fake{}, true)

	uitest.ForWidths(t, []int{1, 2, 3, 5}, func(t *testing.T, w int) {
		for _, h := range []int{3, 20} {
			uitest.AssertFits(t, loadedView.View(w, h), w, h)
			uitest.AssertFits(t, unloadedView.View(w, h), w, h)
		}
	})
}

// Branch names with hidden characters show a visible marker in the merge
// confirm (audit finding 4).
func TestMRMergeConfirmMarksHiddenBranchCharacters(t *testing.T) {
	for _, branch := range []string{"ma\u200bin", "main\u200d"} {
		mrs := fixtures()
		mrs[0].Target = branch
		v := loaded(newTestView(&gitlabtest.Fake{}, true), mrs)
		v, _ = key(v, "m")
		v = press(v, "ctrl+s")
		out := uitest.Strip(v.View(120, 30))
		line := ""
		for _, l := range strings.Split(out, "\n") {
			if strings.Contains(l, "│ Merge !52 (") {
				line = l
			}
		}
		if !strings.Contains(line, "into ma") || !strings.Contains(line, "\ufffd") || strings.ContainsAny(line, "\u200b\u200d") {
			t.Errorf("branch %q: hidden character not shown as U+FFFD:\n%s", branch, out)
		}
	}
}

func wantAction(t *testing.T, msgs []tea.Msg, action string) {
	t.Helper()
	if got := viewtest.ToastActions(msgs); !slices.Equal(got, []string{action}) {
		t.Fatalf("toast actions = %v, want [%s]", got, action)
	}
}

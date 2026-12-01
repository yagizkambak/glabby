package environments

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
	"gitlab.com/yagizkambak/glabby/internal/poller"
	"gitlab.com/yagizkambak/glabby/internal/telemetry"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest/viewtest"
)

var fixedNow = time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

func ago(d time.Duration) time.Time { return fixedNow.Add(-d) }

func envFixtures() []model.Environment {
	return []model.Environment{
		{
			ID: 1, Name: "production", Tier: "production", State: "available", ApprovalsNeeded: 2, ApproverGroups: []string{"release-managers"},
			Last: &model.Deployment{ID: 8120, IID: 812, Status: "blocked", Ref: "main", SHA: "a1b2c3d4", User: "mert", CreatedAt: ago(2 * time.Hour), DeployableJobID: 99, PipelineID: 3126, ApprovalsGiven: 1},
		},
		{
			ID: 2, Name: "staging", Tier: "staging", State: "available",
			Last: &model.Deployment{ID: 7000, IID: 700, Status: "success", Ref: "develop", SHA: "aaaa1111", User: "alice", CreatedAt: ago(5 * time.Minute), DeployableJobID: 77},
		},
		{
			ID: 3, Name: "review/feat-x", Tier: "development", State: "stopped",
			Last: &model.Deployment{ID: 6000, IID: 600, Status: "success", Ref: "feat/x", SHA: "bbbb2222", User: "bob", CreatedAt: ago(72 * time.Hour)},
		},
		{
			ID: 4, Name: "dev", Tier: "development", State: "available",
			Last: &model.Deployment{ID: 5000, IID: 500, Status: "running", Ref: "main", SHA: "cccc3333", User: "carol", CreatedAt: ago(time.Minute)},
		},
	}
}

func prodDeployments() []model.Deployment {
	return []model.Deployment{
		{ID: 8120, IID: 812, Status: "blocked", Ref: "main", SHA: "a1b2c3d4", User: "mert", CreatedAt: ago(2 * time.Hour), DeployableJobID: 99, PipelineID: 3126, ApprovalsGiven: 1},
		{ID: 8110, IID: 811, Status: "success", Ref: "main", SHA: "b2c3d4e5", User: "alice", CreatedAt: ago(18 * time.Hour), DeployableJobID: 88, PipelineID: 3125},
		{ID: 8100, IID: 810, Status: "success", Ref: "main", SHA: "9d8e7f60", User: "bob", CreatedAt: ago(48 * time.Hour), DeployableJobID: 87, PipelineID: 3124},
		{ID: 8090, IID: 809, Status: "failed", Ref: "main", SHA: "0a0b0c0d", User: "bob", CreatedAt: ago(72 * time.Hour), DeployableJobID: 86, PipelineID: 3123},
		{ID: 8080, IID: 808, Status: "success", Ref: "main", SHA: "11223344", User: "bob", CreatedAt: ago(96 * time.Hour), DeployableJobID: 85, PipelineID: 3122},
	}
}

type harness struct {
	v    *View
	fake *gitlabtest.Fake
}

func newHarness(canWrite bool) *harness {
	fake := &gitlabtest.Fake{
		ListEnvironmentsFn: func(context.Context, string) ([]model.Environment, error) { return envFixtures(), nil },
		ListDeploymentsFn: func(_ context.Context, _, env string, _ int) ([]model.Deployment, error) {
			if env == "production" {
				return prodDeployments(), nil
			}
			for _, e := range envFixtures() {
				if e.Name == env {
					return []model.Deployment{*e.Last}, nil
				}
			}
			return nil, nil
		},
	}
	d := ui.Deps{Client: fake, Context: config.Context{Name: "t", Host: "gitlab.com"}, Project: "g/p", CanWrite: canWrite}
	return &harness{v: newView(d, func() time.Time { return fixedNow }), fake: fake}
}

// feed delivers a message and runs the returned command, feeding its results back.
func (h *harness) feed(msg tea.Msg) []tea.Msg {
	nv, cmd := h.v.Update(msg)
	h.v = nv.(*View)
	var seen []tea.Msg
	for _, m := range uitest.Msgs(cmd) {
		switch m.(type) {
		case depsMsg, actionDoneMsg:
			seen = append(seen, h.feed(m)...)
		default:
			seen = append(seen, m)
		}
	}
	return seen
}

func (h *harness) load() { h.feed(LoadedMsg{Key: h.v.Subscriptions()[0].Key, Items: envFixtures()}) }

func (h *harness) key(s string) []tea.Msg { return h.feed(uitest.Key(s)) }

func (h *harness) typeText(s string) {
	for _, r := range s {
		if r == ' ' {
			h.feed(uitest.Key("space"))
			continue
		}
		h.feed(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
}

func count(calls []string, name string) int {
	n := 0
	for _, c := range calls {
		if c == name {
			n++
		}
	}
	return n
}

func toastOf(t *testing.T, ms []tea.Msg) string {
	t.Helper()
	for _, m := range ms {
		if tm, ok := m.(ui.ToastMsg); ok {
			return tm.Text
		}
	}
	t.Fatalf("no toast in %v", ms)
	return ""
}

func TestEnvRendersColumns(t *testing.T) {
	uitest.ForWidths(t, []int{80, 118, 200}, func(t *testing.T, w int) {
		h := newHarness(true)
		h.load()
		uitest.Golden(t, fmt.Sprintf("testdata/env_%d.golden", w), uitest.Strip(h.v.View(w, 30)))
	})
	h := newHarness(true)
	h.load()
	out := uitest.Strip(h.v.View(118, 30))
	for _, want := range []string{
		"ENVIRONMENT", "TIER", "STATE", "LAST DEPLOYMENT", "REF", "BY", "WHEN", "APPROVAL",
		"✓ available", "⊘ stopped", "◐ deploying", "⚑ #812 blocked", "⚑ 2", "main a1b2c3d4",
		"production · deployments", "enter job log", "← waits for 1 approvals", "◆ live now",
		"required 2 approvals from release-managers", "approved 1 of 2", "waiting deploy #812 · main a1b2c3d4", "a approve  x reject with comment",
		" tier all ", " state all ", "/ search",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	sum := uitest.Strip(h.v.Summary(80))
	if sum != "4 environments   ⚑ 1 waiting approval" {
		t.Errorf("summary = %q", sum)
	}
}

func TestEnvNarrowWidths(t *testing.T) {
	loaded, unloaded := loadedHarness(), newHarness(true)
	uitest.ForWidths(t, []int{1, 2, 3}, func(t *testing.T, w int) {
		for _, ht := range []int{3, 20} {
			uitest.AssertFits(t, loaded.v.View(w, ht), w, ht)
			uitest.AssertFits(t, unloaded.v.View(w, ht), w, ht)
		}
	})
}

func TestEnvNoApprovalRules(t *testing.T) {
	h := newHarness(true)
	h.load()
	h.key("j")
	if out := uitest.Strip(h.v.View(118, 30)); !strings.Contains(out, "no approval rules") {
		t.Fatalf("missing no-rules text:\n%s", out)
	}
}

// checkFits renders w x ht, asserts it fits and returns the plain text.
func checkFits(t *testing.T, h *harness, w, ht int) string {
	t.Helper()
	out := h.v.View(w, ht)
	uitest.AssertFits(t, out, w, ht)
	return uitest.Strip(out)
}

func loadedHarness() *harness {
	h := newHarness(true)
	h.load()
	return h
}

func TestEnvFitsEverySize(t *testing.T) {
	h := loadedHarness()
	for _, w := range []int{80, 118, 200} {
		for _, ht := range []int{1, 4, 8, 12, 20, 30} {
			checkFits(t, h, w, ht)
		}
	}
}

func TestEnvDockLayout(t *testing.T) {
	h := loadedHarness()
	for _, tc := range []struct {
		w, ht  int
		beside bool
	}{{118, 30, true}, {200, 30, true}, {117, 40, false}, {80, 40, false}} {
		out := checkFits(t, h, tc.w, tc.ht)
		l := dockLine(out, "production · deployments")
		if got := strings.Contains(l, "┌─ approval"); got != tc.beside {
			t.Errorf("%d columns: boxes beside = %v, want %v: %q", tc.w, got, tc.beside, l)
		}
		if !tc.beside && dockLine(out, "┌─ approval") == "" {
			t.Errorf("%d columns should stack the approval box:\n%s", tc.w, out)
		}
	}
}

func TestEnvDockShortTerminal(t *testing.T) {
	h := loadedHarness()
	// The approval box is dropped first, then the dock.
	short := checkFits(t, h, 80, 17)
	if strings.Contains(short, "┌─ approval") || !strings.Contains(short, "deployments") {
		t.Errorf("height 17 should keep only the deployments box:\n%s", short)
	}
	if tiny := checkFits(t, h, 80, 9); strings.Contains(tiny, "deployments") {
		t.Errorf("height 9 should drop the dock:\n%s", tiny)
	}
}

func TestEnvFitsInTechInnovationTheme(t *testing.T) {
	t.Cleanup(func() { _ = theme.Apply("") })
	h := loadedHarness()
	if err := theme.Apply("tech-innovation"); err != nil {
		t.Fatal(err)
	}
	for _, w := range []int{80, 118, 200} {
		checkFits(t, h, w, 30)
	}
}

// dockLine is the first line of out holding sub, or "".
func dockLine(out, sub string) string {
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, sub) {
			return l
		}
	}
	return ""
}

func TestEnvStoppedRowIsDim(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })
	t.Cleanup(func() { _ = theme.Apply("") })

	h := loadedHarness()
	var stopped, live string
	for _, l := range strings.Split(h.v.View(118, 30), "\n") {
		plain := uitest.Strip(l)
		if strings.Contains(plain, "review/feat-x") && strings.Contains(plain, "⊘ stopped") {
			stopped = l
		}
		if strings.Contains(plain, "staging") && strings.Contains(l, "✓ available") {
			live = l
		}
	}
	if stopped == "" || live == "" {
		t.Fatalf("rows not found:\n%s", h.v.View(118, 30))
	}
	dimOn := strings.Split(theme.Dim.Render("x"), "x")[0]
	okOn := strings.Split(theme.OK.Render("x"), "x")[0]
	if !strings.Contains(stopped, dimOn) || strings.Contains(stopped, okOn) {
		t.Errorf("stopped row not Dim: %q", stopped)
	}
	if !strings.Contains(live, okOn) {
		t.Errorf("available row lost its OK colour: %q", live)
	}
}

func TestEnvStateChipCycles(t *testing.T) {
	h := loadedHarness()
	for _, tc := range []struct {
		state       string
		has, hasNot string
	}{
		{"available", " state available ", "review/feat-x"},
		{"stopped", "review/feat-x", "staging "},
	} {
		h.key("S")
		out := uitest.Strip(h.v.View(118, 30))
		if h.v.state != tc.state || !strings.Contains(out, tc.has) || strings.Contains(out, tc.hasNot) {
			t.Errorf("state=%s: has %q / lacks %q failed:\n%s", tc.state, tc.has, tc.hasNot, out)
		}
	}
	h.key("S")
	if h.v.state != stateAll || len(h.v.visible()) != 4 {
		t.Errorf("S should cycle back to all, got %q", h.v.state)
	}
}

func TestEnvDeploymentsCachedPerEnvironment(t *testing.T) {
	h := newHarness(true)
	h.load() // selects production: one fetch
	if n := count(h.fake.CallNames(), "ListDeployments"); n != 1 {
		t.Fatalf("after load: %d fetches, want 1", n)
	}
	h.key("j") // staging
	if n := count(h.fake.CallNames(), "ListDeployments"); n != 2 {
		t.Fatalf("after j: %d fetches, want 2", n)
	}
	for range 3 {
		h.key("k")
		h.key("j")
	}
	h.key("j") // review/feat-x
	h.key("k")
	if n := count(h.fake.CallNames(), "ListDeployments"); n != 3 {
		t.Fatalf("cursor moves refetched cached environments: %d fetches, want 3", n)
	}
	// A list refresh never refetches, even past the TTL.
	h.v.now = func() time.Time { return fixedNow.Add(2 * deployTTL) }
	h.load()
	if n := count(h.fake.CallNames(), "ListDeployments"); n != 3 {
		t.Fatalf("list refresh refetched: %d", n)
	}
	// Moving onto an expired entry fetches once.
	h.key("k")
	h.key("j")
	if n := count(h.fake.CallNames(), "ListDeployments"); n < 4 {
		t.Fatalf("expired entry not refetched: %d", n)
	}
	before := count(h.fake.CallNames(), "ListDeployments")
	h.key("k")
	h.key("j")
	if n := count(h.fake.CallNames(), "ListDeployments"); n != before {
		t.Fatalf("fresh entry refetched: %d vs %d", n, before)
	}
	// Dock cursor moves never fetch.
	h.key("tab")
	h.key("j")
	h.key("k")
	if n := count(h.fake.CallNames(), "ListDeployments"); n != before {
		t.Fatalf("dock moves fetched: %d vs %d", n, before)
	}
	if n := count(h.fake.CallNames(), "ListEnvironments"); n != 0 {
		t.Fatalf("view fetched the list itself: %d", n)
	}
}

func TestEnvSubscriptionKey(t *testing.T) {
	h := newHarness(true)
	jobs := h.v.Subscriptions()
	if len(jobs) != 1 || jobs[0].Key != "environments:g/p" || jobs[0].Interval != 15*time.Second {
		t.Fatalf("jobs = %+v", jobs)
	}
	msg, done, err := jobs[0].Fetch(context.Background())
	if lm, ok := msg.(LoadedMsg); err != nil || done || !ok || len(lm.Items) != 4 || lm.Key != jobs[0].Key {
		t.Fatalf("fetch: %v %v %v", msg, done, err)
	}
	h.feed(LoadedMsg{Key: "environments:other", Items: envFixtures()})
	if len(h.v.envs) != 0 {
		t.Fatal("stale LoadedMsg applied")
	}
	h.load()
	h.feed(poller.ErrMsg{Key: h.v.key(), Err: errors.New("boom")})
	if out := uitest.Strip(h.v.View(118, 30)); !strings.Contains(out, "production") {
		t.Fatalf("error replaced the list:\n%s", out)
	}
	m := Module()
	if m.Name != "environments" || m.Alias != "env" || !m.NeedsProject || m.New == nil {
		t.Fatalf("%+v", m)
	}
}

func TestEnvRollbackTargets(t *testing.T) {
	items := prodDeployments()
	got := rollbackTargets(items)
	if len(got) != 2 || got[0].IID != 810 || got[1].IID != 808 {
		t.Fatalf("targets = %+v", got)
	}
	if rollbackTargets(items[:1]) != nil || rollbackTargets(nil) != nil {
		t.Fatal("no live deployment means no targets")
	}
	if i := liveIndex(items); i != 1 {
		t.Fatalf("live = %d", i)
	}
}

// tryRollback moves the dock cursor and presses R. It returns the toast text
// and whether the rollback modal opened (the modal is closed again).
func (h *harness) tryRollback(t *testing.T, moves int) (toast string, opened bool) {
	t.Helper()
	for range moves {
		h.key("j")
	}
	ms := h.key("R")
	if h.v.pending.Active() {
		h.key("esc")
		return "", true
	}
	return toastOf(t, ms), false
}

func TestEnvRollbackRefusals(t *testing.T) {
	h := loadedHarness()
	h.key("tab")
	// Cursor on blocked #812, live #811, valid target #810 and failed #809.
	for _, step := range []struct {
		name  string
		moves int
		want  string // toast text; "" means the modal opens
	}{
		{"blocked", 0, "cannot roll back to a blocked deployment"},
		{"live", 1, "#811 is live"},
		{"target", 1, ""},
		{"failed", 1, "cannot roll back to a failed deployment"},
	} {
		toast, opened := h.tryRollback(t, step.moves)
		if opened != (step.want == "") || !strings.Contains(toast, step.want) {
			t.Errorf("%s: opened=%v toast=%q, want %q", step.name, opened, toast, step.want)
		}
	}
	if n := count(h.fake.CallNames(), "RollbackDeployment"); n != 0 {
		t.Fatalf("rollback called %d times without a target", n)
	}
	h.key("k") // back to #810
	if out := uitest.Strip(h.v.View(118, 30)); !strings.Contains(out, "↺ rollback target") {
		t.Fatalf("target note missing:\n%s", out)
	}
}

func TestEnvRollbackModalText(t *testing.T) {
	h := newHarness(true)
	h.load()
	h.key("tab")
	h.key("j")
	h.key("j") // #810
	h.key("R")
	if !h.v.pending.Active() || !h.v.CapturingInput() {
		t.Fatal("rollback modal not open")
	}
	out := uitest.Strip(h.v.View(118, 30))
	for _, want := range []string{
		"rollback production", "Re-deploy #810 to production?", "live #811 main b2c3d4e5",
		"target #810 main 9d8e7f60 · 2d", "Runs the deploy job of pipeline #3124 again.", "Cancel", "Rollback",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("modal missing %q:\n%s", want, out)
		}
	}
	// Nothing happens until confirmed; esc cancels.
	h.key("esc")
	if h.v.pending.Active() || count(h.fake.CallNames(), "RollbackDeployment") != 0 {
		t.Fatal("esc must cancel without calling the API")
	}
	h.key("R")
	var target model.Deployment
	h.fake.RollbackDeploymentFn = func(_ context.Context, _ string, d model.Deployment) (model.JobState, error) {
		target = d
		return model.JobState{}, nil
	}
	ms := h.key("enter")
	if target.IID != 810 || count(h.fake.CallNames(), "RollbackDeployment") != 1 {
		t.Fatalf("rollback target = %+v", target)
	}
	var refreshed bool
	for _, m := range ms {
		if _, ok := m.(ui.RefreshMsg); ok {
			refreshed = true
		}
	}
	if !refreshed || !strings.Contains(toastOf(t, ms), "rolling back production to #810") {
		t.Fatalf("outcome msgs: %v", ms)
	}
}

func TestEnvRejectNeedsComment(t *testing.T) {
	h := newHarness(true)
	h.load()
	h.key("x")
	if h.v.form == nil {
		t.Fatal("reject form not open")
	}
	h.key("ctrl+s") // empty comment
	if h.v.form == nil || count(h.fake.CallNames(), "ApproveDeployment") != 0 {
		t.Fatal("reject without a comment must stay in the form")
	}
	if out := uitest.Strip(h.v.View(118, 30)); !strings.Contains(out, "Comment is required") {
		t.Fatalf("missing validation message:\n%s", out)
	}
	var gotApprove bool
	var gotComment string
	var gotID int
	h.fake.ApproveDeploymentFn = func(_ context.Context, _ string, id int, approve bool, comment string) error {
		gotID, gotApprove, gotComment = id, approve, comment
		return nil
	}
	h.typeText("not now")
	ms := h.key("ctrl+s")
	if h.v.form != nil || gotID != 8120 || gotApprove || gotComment != "not now" {
		t.Fatalf("reject call: id=%d approve=%v comment=%q form=%v", gotID, gotApprove, gotComment, h.v.form)
	}
	if !strings.Contains(toastOf(t, ms), "rejected #812") {
		t.Fatalf("msgs: %v", ms)
	}
	// Approve takes an empty comment.
	h.key("a")
	h.key("ctrl+s")
	if gotID != 8120 || !gotApprove || gotComment != "" || count(h.fake.CallNames(), "ApproveDeployment") != 2 {
		t.Fatalf("approve call: id=%d approve=%v comment=%q", gotID, gotApprove, gotComment)
	}
	// Environments without a waiting deployment refuse.
	h.key("j")
	if ms := h.key("a"); h.v.form != nil || !strings.Contains(toastOf(t, ms), "no deployment waiting") {
		t.Fatalf("approve on a non-blocked env: %v", ms)
	}
}

func TestEnvStopConfirm(t *testing.T) {
	h := newHarness(true)
	h.load()
	h.key("j") // staging
	h.key("s")
	if !h.v.pending.Active() || !strings.Contains(uitest.Strip(h.v.View(118, 30)), "stop staging") {
		t.Fatal("stop confirm not shown")
	}
	h.key("n")
	if h.v.pending.Active() || count(h.fake.CallNames(), "StopEnvironment") != 0 {
		t.Fatal("cancel must not stop")
	}
	var id int
	h.fake.StopEnvironmentFn = func(_ context.Context, _ string, envID int) error { id = envID; return nil }
	h.key("s")
	ms := h.key("y")
	if id != 2 || !strings.Contains(toastOf(t, ms), "stopping staging") {
		t.Fatalf("stop id=%d msgs=%v", id, ms)
	}
	wantAction(t, ms, telemetry.ActionEnvironment)
	// Failure shows an error toast and no refresh.
	h.fake.StopEnvironmentFn = func(context.Context, string, int) error { return errors.New("boom") }
	h.key("s")
	ms = h.key("y")
	for _, m := range ms {
		if _, ok := m.(ui.RefreshMsg); ok {
			t.Fatal("refresh after a failed write")
		}
	}
	if !strings.Contains(toastOf(t, ms), "boom") {
		t.Fatalf("msgs: %v", ms)
	}
	// A stopped environment cannot be stopped again.
	h.key("j")
	if ms := h.key("s"); h.v.pending.Active() || !strings.Contains(toastOf(t, ms), "already stopped") {
		t.Fatalf("stop on stopped env: %v", ms)
	}
}

func TestEnvReadOnlyBlocksWrites(t *testing.T) {
	h := newHarness(false)
	h.load()
	h.key("tab")
	h.key("j")
	h.key("j")
	for _, k := range []string{"a", "x", "R", "s"} {
		ms := h.key(k)
		if got := toastOf(t, ms); got != "read-only token (needs api scope)" {
			t.Errorf("%s: toast %q", k, got)
		}
		if h.v.pending.Active() || h.v.form != nil {
			t.Errorf("%s opened a modal in read-only mode", k)
		}
	}
	for _, name := range []string{"ApproveDeployment", "RollbackDeployment", "StopEnvironment"} {
		if count(h.fake.CallNames(), name) != 0 {
			t.Errorf("%s called in read-only mode", name)
		}
	}
	for _, hint := range h.v.Hints() {
		switch hint.Key {
		case "a", "x", "R", "s":
			if !hint.Disabled {
				t.Errorf("hint %s should be disabled", hint.Key)
			}
		}
	}
}

func TestEnvEnterPushesJobLog(t *testing.T) {
	h := newHarness(true)
	h.load()
	h.key("tab")
	h.key("j") // #811, job 88
	ms := h.key("enter")
	if len(ms) != 1 {
		t.Fatalf("msgs: %v", ms)
	}
	if _, ok := ms[0].(ui.PushMsg); !ok {
		t.Fatalf("enter should push the job log, got %T", ms[0])
	}
	// A deployment without a job explains itself.
	h2 := newHarness(true)
	h2.load()
	h2.key("j")
	h2.key("j") // review/feat-x: last deployment has no job
	if ms := h2.key("enter"); !strings.Contains(toastOf(t, ms), "has no job") {
		t.Fatalf("msgs: %v", ms)
	}
}

func TestEnvSearchFilters(t *testing.T) {
	h := newHarness(true)
	h.load()
	h.key("/")
	if !h.v.CapturingInput() {
		t.Fatal("search should capture input")
	}
	h.typeText("stag")
	if out := uitest.Strip(h.v.View(118, 30)); !strings.Contains(out, "/ stag█") || strings.Contains(out, "review/feat-x") {
		t.Fatalf("filter not applied:\n%s", out)
	}
	h.key("enter")
	if out := uitest.Strip(h.v.View(118, 30)); !strings.Contains(out, " name stag ") {
		t.Fatalf("chip missing:\n%s", out)
	}
	h.key("esc")
	if len(h.v.visible()) != 4 {
		t.Fatalf("esc should clear the filter, %d visible", len(h.v.visible()))
	}
}

func TestEnvLongNameKeepsWidths(t *testing.T) {
	h := newHarness(true)
	envs := envFixtures()
	envs[0].Name = "review/" + strings.Repeat("very-long-branch-", 3) + "name-x"
	h.feed(LoadedMsg{Key: h.v.key(), Items: envs})
	for _, w := range []int{1, 2, 80, 117, 118, 200} {
		for _, l := range strings.Split(h.v.View(w, 30), "\n") {
			if lw := ansi.StringWidth(l); lw > w {
				t.Fatalf("width %d: line is %d cells: %q", w, lw, l)
			}
		}
	}
}

func TestEnvStaleDeploymentsIgnored(t *testing.T) {
	h := newHarness(true)
	h.feed(LoadedMsg{Key: h.v.key(), Items: envFixtures()})
	h.v.cache = map[string]*depEntry{}
	old := h.v.ensureDeps(false)
	delete(h.v.cache, "production")
	fresh := h.v.ensureDeps(false)
	if old == nil || fresh == nil {
		t.Fatal("expected two fetches")
	}
	h.feed(old()) // superseded: must not complete the newer entry
	if !h.v.cache["production"].fetching {
		t.Fatal("stale result applied to a newer entry")
	}
	h.feed(fresh())
	if h.v.cache["production"].fetching {
		t.Fatal("fresh result not applied")
	}
}

func fetches(h *harness) int { return count(h.fake.CallNames(), "ListDeployments") }

func TestEnvCacheInvalidation(t *testing.T) {
	h := newHarness(true)
	h.load()
	if fetches(h) != 1 {
		t.Fatal("setup")
	}
	// A write invalidates the cache; the next list refresh refetches within the TTL.
	h.feed(actionDoneMsg{Env: "production"})
	h.load()
	if fetches(h) != 2 {
		t.Fatalf("after write: %d fetches, want 2", fetches(h))
	}
	// A changed newest deployment refetches once.
	envs := envFixtures()
	envs[0].Last = &model.Deployment{ID: 9999, IID: 813, Status: "running", Ref: "main", SHA: "abcd1234"}
	h.feed(LoadedMsg{Key: h.v.key(), Items: envs})
	if fetches(h) != 3 {
		t.Fatalf("after change: %d fetches, want 3", fetches(h))
	}
	h.feed(LoadedMsg{Key: h.v.key(), Items: envs})
	if fetches(h) != 3 {
		t.Fatalf("unchanged list refetched: %d", fetches(h))
	}
}

func TestEnvErrorEntryRetries(t *testing.T) {
	h := newHarness(true)
	h.fake.ListDeploymentsFn = func(context.Context, string, string, int) ([]model.Deployment, error) {
		return nil, errors.New("boom")
	}
	h.load()
	h.key("j")
	h.key("k")
	if fetches(h) != 3 {
		t.Fatalf("error entries must retry on selection: %d fetches", fetches(h))
	}
}

func TestEnvHintRollbackDisabledOffTarget(t *testing.T) {
	h := newHarness(true)
	h.load()
	rDisabled := func() bool {
		for _, hint := range h.v.Hints() {
			if hint.Key == "R" {
				return hint.Disabled
			}
		}
		t.Fatal("no R hint")
		return false
	}
	if !rDisabled() { // cursor on the blocked #812
		t.Fatal("R should be disabled on a blocked deployment")
	}
	h.key("tab")
	h.key("j")
	h.key("j") // #810
	if rDisabled() {
		t.Fatal("R should be enabled on a rollback target")
	}
}

func TestEnvSearchFetchesOnApply(t *testing.T) {
	h := newHarness(true)
	h.load()
	before := fetches(h)
	h.key("/")
	h.typeText("stag")
	if fetches(h) != before {
		t.Fatalf("typing fetched: %d -> %d", before, fetches(h))
	}
	h.key("enter")
	if fetches(h) != before+1 {
		t.Fatalf("apply should fetch once: %d -> %d", before, fetches(h))
	}
}

func TestEnvLoadErrorRenders(t *testing.T) {
	h := newHarness(true)
	h.feed(poller.ErrMsg{Key: h.v.key(), Err: errors.New("boom")})
	out := uitest.Strip(h.v.View(118, 30))
	if !strings.Contains(out, "could not load environments: boom") || strings.Contains(out, "loading…") {
		t.Fatalf("missing error line:\n%s", out)
	}
}

// A deployment ref with a hidden character must show a visible marker in the
// rollback confirm, so it cannot pass for the clean ref (audit finding 4).
func TestEnvRollbackModalMarksHiddenRefCharacters(t *testing.T) {
	for _, ref := range []string{"ma\u200bin", "main\u200d"} {
		h := newHarness(true)
		h.fake.ListDeploymentsFn = func(context.Context, string, string, int) ([]model.Deployment, error) {
			ds := prodDeployments()
			ds[1].Ref, ds[2].Ref = ref, ref
			return ds, nil
		}
		h.load()
		h.key("tab")
		h.key("j")
		h.key("j")
		h.key("R")
		out := uitest.Strip(h.v.View(118, 30))
		for _, l := range strings.Split(out, "\n") {
			if !strings.Contains(l, "│ live #811") && !strings.Contains(l, "│ target #810") {
				continue
			}
			if !strings.Contains(l, "\ufffd") || strings.ContainsAny(l, "\u200b\u200d") {
				t.Errorf("ref %q: hidden character not shown as U+FFFD in %q", ref, l)
			}
		}
		if !strings.Contains(out, "live #811 ma") {
			t.Errorf("ref %q: modal missing:\n%s", ref, out)
		}
	}
}

func TestEnvRowShowsNeededApprovalsOnly(t *testing.T) {
	h := newHarness(true)
	items := []model.Environment{
		{
			ID: 1, Name: "production", Tier: "production", State: "available", ApprovalsNeeded: 2,
			Last: &model.Deployment{
				ID: 8120, IID: 812, Status: "blocked", Ref: "main", SHA: "a1b2c3d4",
				User: "mert", CreatedAt: ago(2 * time.Hour), ApprovalsGiven: 0,
			},
		},
	}
	h.feed(LoadedMsg{Key: h.v.Subscriptions()[0].Key, Items: items})
	out := uitest.Strip(h.v.View(118, 30))
	if strings.Contains(out, "0/2") {
		t.Fatalf("rendered output must not contain 0/2:\n%s", out)
	}
	var rowLine string
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "production") && strings.Contains(l, "⚑ #812 blocked") {
			rowLine = l
			break
		}
	}
	if rowLine == "" {
		t.Fatalf("production row not found in:\n%s", out)
	}
	if !strings.Contains(rowLine, "⚑ 2") {
		t.Errorf("expected row to contain %q, got %q", "⚑ 2", rowLine)
	}
}

func assertApprovalRow(t *testing.T, h *harness, want string, forbid []string) {
	t.Helper()
	for _, w := range []int{1, 2, 3} {
		uitest.AssertFits(t, h.v.View(w, 20), w, 20)
	}
	for _, w := range []int{80, 118, 200} {
		out := checkFits(t, h, w, 30)
		rowLine := dockLine(out, "prod")
		if rowLine == "" {
			t.Fatalf("width %d: prod row missing:\n%s", w, out)
		}
		if !strings.HasSuffix(strings.TrimSpace(rowLine), want) {
			t.Errorf("width %d: row %q does not end with %q", w, rowLine, want)
		}
		for _, bad := range forbid {
			if strings.Contains(rowLine, bad) {
				t.Errorf("width %d: row %q must not contain %q", w, rowLine, bad)
			}
		}
	}
}

func TestEnvRowApprovalEdgeCases(t *testing.T) {
	cases := []struct {
		name   string
		env    model.Environment
		want   string
		forbid []string
	}{
		{
			name: "zero needed on blocked shows dash",
			env: model.Environment{
				ID: 1, Name: "prod", Tier: "production", State: "available", ApprovalsNeeded: 0,
				Last: &model.Deployment{ID: 10, IID: 10, Status: "blocked", Ref: "main", SHA: "abc12345", User: "u", CreatedAt: ago(time.Hour)},
			},
			want:   "—",
			forbid: []string{"⚑ 0", "0/0"},
		},
		{
			name: "double-digit needed with zero given",
			env: model.Environment{
				ID: 2, Name: "prod", Tier: "production", State: "available", ApprovalsNeeded: 10,
				Last: &model.Deployment{ID: 11, IID: 11, Status: "blocked", Ref: "main", SHA: "abc12345", User: "u", CreatedAt: ago(time.Hour), ApprovalsGiven: 0},
			},
			want:   "⚑ 10",
			forbid: []string{"0/10", "⚑ 0"},
		},
		{
			name: "non-blocked running with needed approvals shows dash",
			env: model.Environment{
				ID: 3, Name: "prod", Tier: "production", State: "available", ApprovalsNeeded: 2,
				Last: &model.Deployment{ID: 12, IID: 12, Status: "running", Ref: "main", SHA: "abc12345", User: "u", CreatedAt: ago(time.Hour), ApprovalsGiven: 1},
			},
			want:   "—",
			forbid: []string{"⚑ 2", "1/2"},
		},
		{
			name: "non-blocked success with needed approvals shows dash",
			env: model.Environment{
				ID: 4, Name: "prod", Tier: "production", State: "available", ApprovalsNeeded: 2,
				Last: &model.Deployment{ID: 13, IID: 13, Status: "success", Ref: "main", SHA: "abc12345", User: "u", CreatedAt: ago(time.Hour), ApprovalsGiven: 2},
			},
			want:   "—",
			forbid: []string{"⚑ 2", "2/2"},
		},
		{
			name:   "no deployment yet with needed approvals shows dash",
			env:    model.Environment{ID: 5, Name: "prod", Tier: "production", State: "available", ApprovalsNeeded: 2},
			want:   "—",
			forbid: []string{"⚑ 2"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(true)
			h.feed(LoadedMsg{Key: h.v.Subscriptions()[0].Key, Items: []model.Environment{tc.env}})
			assertApprovalRow(t, h, tc.want, tc.forbid)
		})
	}
}

func wantAction(t *testing.T, msgs []tea.Msg, action string) {
	t.Helper()
	if got := viewtest.ToastActions(msgs); !slices.Equal(got, []string{action}) {
		t.Fatalf("toast actions = %v, want [%s]", got, action)
	}
}

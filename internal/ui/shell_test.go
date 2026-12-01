package ui

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"gitlab.com/yagizkambak/glabby/internal/app"
	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/download"
	"gitlab.com/yagizkambak/glabby/internal/gitlab/gitlabtest"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/poller"
	"gitlab.com/yagizkambak/glabby/internal/ratelimit"
	"gitlab.com/yagizkambak/glabby/internal/state"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

type fakeView struct {
	capture bool
	inits   int
	title   string
	subs    []poller.Job
	hints   []Hint
	got     []tea.Msg
}

func (f *fakeView) Init() tea.Cmd        { f.inits++; return nil }
func (f *fakeView) CapturingInput() bool { return f.capture }
func (f *fakeView) Update(m tea.Msg) (View, tea.Cmd) {
	f.got = append(f.got, m)
	return f, nil
}
func (f *fakeView) View(_, _ int) string { return "body of " + f.title }
func (f *fakeView) Title() string        { return f.title }
func (f *fakeView) Hints() []Hint {
	if f.hints != nil {
		return f.hints
	}
	return []Hint{{Key: "q", Label: "quit"}}
}
func (f *fakeView) Subscriptions() []poller.Job { return f.subs }

type fakeSub struct{ calls [][]poller.Job }

func (f *fakeSub) Set(j []poller.Job) { f.calls = append(f.calls, j) }

func fakeModules() []Module {
	mk := func(title string, key poller.Key) func(Deps) View {
		return func(Deps) View {
			return &fakeView{title: title, subs: []poller.Job{{Key: key}}}
		}
	}
	return []Module{
		{Name: "pipelines", Alias: "pl", Description: "CI pipelines", New: mk("pipelines", "pl")},
		{Name: "merge_requests", Alias: "mr", Description: "Merge requests", New: mk("merge_requests", "mr")},
	}
}

func newTestShell(t *testing.T, stats ratelimit.Stats) (*Shell, *fakeSub) {
	t.Helper()
	sub := &fakeSub{}
	deps := Deps{
		Client:  &gitlabtest.Fake{Stats: stats},
		Context: config.Context{Name: "work", Host: "gitlab.com"},
		Project: "grp/proj",
	}
	s := NewShell(deps, fakeModules(), "pipelines", sub)
	s.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	return s, sub
}

func key(s *Shell, k tea.KeyMsg) { s.Update(k) }

func runes(r string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(r)} }

func TestShellPaletteOpensAndSwitches(t *testing.T) {
	s, sub := newTestShell(t, ratelimit.Stats{})
	key(s, runes(":"))
	key(s, runes("m"))
	key(s, runes("r"))
	if out := ansi.Strip(s.View()); !strings.Contains(out, ":mr") {
		t.Fatalf("palette not rendered:\n%s", out)
	}
	key(s, tea.KeyMsg{Type: tea.KeyEnter})
	if got := s.top().Title(); got != "merge_requests" {
		t.Fatalf("top = %q", got)
	}
	last := sub.calls[len(sub.calls)-1]
	if len(last) != 1 || last[0].Key != "mr" {
		t.Fatalf("Set not called with mr subscriptions: %+v", last)
	}
	if len(s.stack) != 1 {
		t.Fatalf("stack = %d", len(s.stack))
	}
}

func TestShellEscPops(t *testing.T) {
	s, sub := newTestShell(t, ratelimit.Stats{})
	s.Update(PushMsg{View: &fakeView{title: "#1428", subs: []poller.Job{{Key: "p1428"}}}})
	if s.top().Title() != "#1428" {
		t.Fatal("push failed")
	}
	if out := ansi.Strip(s.View()); !strings.Contains(out, "pipelines › #1428") {
		t.Fatalf("crumb stack missing:\n%s", out)
	}
	key(s, tea.KeyMsg{Type: tea.KeyEsc})
	if s.top().Title() != "pipelines" {
		t.Fatalf("top = %q", s.top().Title())
	}
	last := sub.calls[len(sub.calls)-1]
	if len(last) != 1 || last[0].Key != "pl" {
		t.Fatalf("Set after pop: %+v", last)
	}
}

func TestShellEscKeepsLastView(t *testing.T) {
	s, _ := newTestShell(t, ratelimit.Stats{})
	key(s, tea.KeyMsg{Type: tea.KeyEsc})
	if len(s.stack) != 1 || s.top().Title() != "pipelines" {
		t.Fatalf("stack = %d", len(s.stack))
	}
}

func TestShellTopBarShowsRateLimit(t *testing.T) {
	s, _ := newTestShell(t, ratelimit.Stats{Observed: true, Limit: 2000, Remaining: 1873})
	out := ansi.Strip(s.View())
	for _, want := range []string{"1873/2000", "work", "grp/proj", "⟳ 5s"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestTopBarContextBadge(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })
	s, _ := newTestShell(t, ratelimit.Stats{})
	bar := s.topBar()
	if want := theme.CtxBadge.Render(" work "); !strings.Contains(bar, want) {
		t.Fatalf("context not rendered with CtxBadge\nwant substring %q\ngot %q", want, bar)
	}
	if strings.Contains(ansi.Strip(bar), "ctx ") {
		t.Fatalf("old ctx label still present: %q", ansi.Strip(bar))
	}
}

func TestTopBarNarrowTruncatesProjectFirst(t *testing.T) {
	s, _ := newTestShell(t, ratelimit.Stats{})
	s.deps.Project = "grp/a-very-long-project-name-that-cannot-fit"
	s.Update(tea.WindowSizeMsg{Width: 80, Height: 30})
	bar := ansi.Strip(s.topBar())
	if w := ansi.StringWidth(bar); w > 80 {
		t.Fatalf("top bar is %d cells wide, want <= 80: %q", w, bar)
	}
	if !strings.Contains(bar, " "+app.Name+" ") {
		t.Fatalf("app badge lost: %q", bar)
	}
	if !strings.Contains(bar, " work ") {
		t.Fatalf("context name truncated before project: %q", bar)
	}
	if strings.Contains(bar, "grp/a-very-long-project-name-that-cannot-fit") {
		t.Fatalf("project not truncated: %q", bar)
	}
	if !strings.Contains(bar, "grp/a-") {
		t.Fatalf("project removed entirely, want it truncated: %q", bar)
	}
}

func TestShellTopBarUnobserved(t *testing.T) {
	s, _ := newTestShell(t, ratelimit.Stats{})
	if out := ansi.Strip(s.View()); !strings.Contains(out, "⟳ 5s   API —") {
		t.Fatalf("unexpected top bar:\n%s", out)
	}
}

func TestShellTooSmall(t *testing.T) {
	for _, sz := range []struct {
		w, h  int
		small bool
	}{{60, 15, true}, {79, 20, true}, {80, 19, true}, {80, 20, false}} {
		s, _ := newTestShell(t, ratelimit.Stats{})
		s.Update(tea.WindowSizeMsg{Width: sz.w, Height: sz.h})
		out := ansi.Strip(s.View())
		if got := strings.Contains(out, "terminal too small (min 80×20)"); got != sz.small {
			t.Fatalf("%dx%d: notice shown = %v:\n%s", sz.w, sz.h, got, out)
		}
		for _, l := range strings.Split(s.View(), "\n") {
			if w := ansi.StringWidth(l); w > sz.w {
				t.Fatalf("%dx%d: line of %d cells: %q", sz.w, sz.h, w, l)
			}
		}
	}
}

func TestShellToastExpires(t *testing.T) {
	s, _ := newTestShell(t, ratelimit.Stats{})
	s.Update(ToastMsg{Text: "retried"})
	if !strings.Contains(ansi.Strip(s.View()), "retried") {
		t.Fatal("toast not shown")
	}
	for range 31 {
		s.Update(TickMsg{})
	}
	if strings.Contains(ansi.Strip(s.View()), "retried") {
		t.Fatal("toast should have expired")
	}
}

func TestShellForwardsOnlyToTopView(t *testing.T) {
	s, _ := newTestShell(t, ratelimit.Stats{})
	bottom := s.top().(*fakeView)
	top := &fakeView{title: "child"}
	s.Update(PushMsg{View: top})
	s.Update(poller.ErrMsg{Key: "x"})
	// top: ResizeMsg after the push, then the poller error; bottom: only the initial ResizeMsg.
	if len(top.got) != 2 || len(bottom.got) != 1 {
		t.Fatalf("top=%d bottom=%d", len(top.got), len(bottom.got))
	}
}

func TestShellSendsResize(t *testing.T) {
	s, _ := newTestShell(t, ratelimit.Stats{})
	root := s.top().(*fakeView)
	s.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	want := ResizeMsg{Width: 100, Height: 40 - chromeRows}
	if got := root.got[len(root.got)-1]; got != want {
		t.Fatalf("after WindowSizeMsg: %v, want %v", got, want)
	}
	child := &fakeView{title: "child"}
	s.Update(PushMsg{View: child})
	if len(child.got) == 0 || child.got[0] != want {
		t.Fatalf("after push: %v, want first %v", child.got, want)
	}
}

func TestShellRepublishesWhenSubscriptionsChange(t *testing.T) {
	s, sub := newTestShell(t, ratelimit.Stats{})
	s.Init()
	n := len(sub.calls)
	s.Update(TickMsg{})
	s.Update(poller.ErrMsg{Key: "pl"})
	if len(sub.calls) != n {
		t.Fatalf("unexpected Set on unchanged subs: %d", len(sub.calls)-n)
	}
	s.top().(*fakeView).subs = []poller.Job{{Key: "other"}}
	s.Update(TickMsg{})
	if len(sub.calls) != n+1 || sub.calls[n][0].Key != "other" {
		t.Fatalf("expected republish, calls=%d", len(sub.calls)-n)
	}
	s.Update(TickMsg{})
	if len(sub.calls) != n+1 {
		t.Fatal("republished twice")
	}
}

func TestShellForwardsKeysWhileCapturing(t *testing.T) {
	s, _ := newTestShell(t, ratelimit.Stats{})
	v := s.top().(*fakeView)
	v.capture = true
	for _, k := range []tea.KeyMsg{runes("q"), runes(":"), {Type: tea.KeyEsc}} {
		key(s, k)
	}
	if len(v.got) != 4 || s.paletteOpen {
		t.Fatalf("got=%d palette=%v", len(v.got), s.paletteOpen)
	}
	if _, cmd := s.Update(tea.KeyMsg{Type: tea.KeyCtrlC}); cmd == nil {
		t.Fatal("ctrl+c should quit")
	}
}

func TestShellPopDoesNotReinit(t *testing.T) {
	s, _ := newTestShell(t, ratelimit.Stats{})
	root := s.top().(*fakeView)
	s.Update(PushMsg{View: &fakeView{title: "c"}})
	key(s, tea.KeyMsg{Type: tea.KeyEsc})
	if root.inits != 0 {
		t.Fatalf("root re-inited %d times", root.inits)
	}
}

func TestShellPaletteNoMatch(t *testing.T) {
	s, _ := newTestShell(t, ratelimit.Stats{})
	key(s, runes(":"))
	key(s, runes("zz"))
	key(s, tea.KeyMsg{Type: tea.KeyEnter})
	if !s.paletteOpen || !strings.Contains(ansi.Strip(s.View()), `no command or module "zz"`) {
		t.Fatal("palette should stay open with error")
	}
}

func TestShellSendsResizeOnPop(t *testing.T) {
	s, _ := newTestShell(t, ratelimit.Stats{})
	root := s.top().(*fakeView)
	s.Update(PushMsg{View: &fakeView{title: "child"}})
	s.Update(tea.WindowSizeMsg{Width: 90, Height: 33})
	key(s, tea.KeyMsg{Type: tea.KeyEsc})
	want := ResizeMsg{Width: 90, Height: 33 - chromeRows}
	if got := root.got[len(root.got)-1]; got != want {
		t.Fatalf("after pop: %v, want %v", got, want)
	}
}

func TestShellSendsResizeOnModuleSwitch(t *testing.T) {
	s, _ := newTestShell(t, ratelimit.Stats{})
	key(s, runes(":"))
	for _, r := range "mr" {
		key(s, runes(string(r)))
	}
	key(s, tea.KeyMsg{Type: tea.KeyEnter})
	nv, ok := s.top().(*fakeView)
	if !ok || nv.title == "pipelines" {
		t.Fatalf("module switch did not change the view: %T", s.top())
	}
	want := ResizeMsg{Width: 120, Height: 30 - chromeRows}
	if len(nv.got) == 0 || nv.got[0] != want {
		t.Fatalf("after switch: %v, want first %v", nv.got, want)
	}
}

func projectModules() []Module {
	mods := fakeModules()
	mods[0].NeedsProject = true
	return append(mods, Module{
		Name: "projects", Alias: "proj", Description: "Project picker",
		New: func(Deps) View { return &fakeView{title: "projects"} },
	})
}

func TestShellBlocksNeedsProject(t *testing.T) {
	s := NewShell(Deps{Client: &gitlabtest.Fake{}, Context: config.Context{Name: "work", Host: "gitlab.com"}},
		projectModules(), "pipelines", &fakeSub{})
	s.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	if got := s.top().Title(); got != "projects" {
		t.Fatalf("start without project = %q, want the picker", got)
	}
	if out := ansi.Strip(s.View()); !strings.Contains(out, "no project") {
		t.Fatalf("top bar lacks %q:\n%s", "no project", out)
	}
	key(s, runes(":"))
	for _, r := range "pl" {
		key(s, runes(string(r)))
	}
	key(s, tea.KeyMsg{Type: tea.KeyEnter})
	if got := s.top().Title(); got != "projects" {
		t.Fatalf("top = %q after blocked open", got)
	}
	if out := ansi.Strip(s.View()); !strings.Contains(out, "select a project first (:projects)") {
		t.Fatalf("palette error missing:\n%s", out)
	}
}

func TestShellSwitchProject(t *testing.T) {
	rec := state.Recent{Path: filepath.Join(t.TempDir(), "recent.json"), Max: 10}
	s := NewShell(Deps{Client: &gitlabtest.Fake{}, Context: config.Context{Name: "work", Host: "gitlab.com"}, Recent: rec},
		projectModules(), "pipelines", &fakeSub{})
	s.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	_, cmd := s.Update(SwitchProjectMsg{Project: "g/p"})
	if s.deps.Project != "g/p" || s.top().Title() != "pipelines" {
		t.Fatalf("project=%q top=%q", s.deps.Project, s.top().Title())
	}
	runCmd(cmd)
	if got, _ := rec.List("work"); len(got) != 1 || got[0] != "g/p" {
		t.Fatalf("recent = %v", got)
	}
}

// runCmd executes cmd and any batched commands synchronously.
func runCmd(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	if b, ok := cmd().(tea.BatchMsg); ok {
		for _, c := range b {
			runCmd(c)
		}
	}
}

func TestShellSwitchFromPickerOpensStart(t *testing.T) {
	s := NewShell(Deps{Client: &gitlabtest.Fake{}, Context: config.Context{Name: "work", Host: "gitlab.com"}},
		projectModules(), "pipelines", &fakeSub{})
	s.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	if s.top().Title() != "projects" {
		t.Fatalf("top = %q, want the picker first", s.top().Title())
	}
	s.Update(SwitchProjectMsg{Project: "g/p"})
	if got := s.top().Title(); got != "pipelines" {
		t.Fatalf("top = %q after picking, want pipelines", got)
	}
}

func notifyShell(bell io.Writer) *Shell {
	s := NewShell(Deps{Client: &gitlabtest.Fake{}, Context: config.Context{Name: "work", Host: "gitlab.com"}, Project: "grp/proj"},
		fakeModules(), "pipelines", &fakeSub{}, WithBell(bell))
	s.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	return s
}

func TestShellNotifyRingsBell(t *testing.T) {
	var buf bytes.Buffer
	s := notifyShell(&buf)
	s.Update(NotifyMsg{Text: "✓ pipeline #1 passed", OK: true})
	if buf.String() != "\a" {
		t.Fatalf("bell = %q, want \\a", buf.String())
	}
	if out := ansi.Strip(s.View()); !strings.Contains(out, "✓ pipeline #1 passed") {
		t.Fatalf("toast missing:\n%s", out)
	}
}

func TestShellNotifyNoBell(t *testing.T) {
	s := notifyShell(nil)
	s.Update(NotifyMsg{Text: "✕ pipeline #1 failed"})
	if out := ansi.Strip(s.View()); !strings.Contains(out, "✕ pipeline #1 failed") {
		t.Fatalf("toast missing:\n%s", out)
	}
}

func isQuit(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	_, ok := cmd().(tea.QuitMsg)
	return ok
}

func TestShellBareQDoesNotQuit(t *testing.T) {
	s, _ := newTestShell(t, ratelimit.Stats{})
	_, cmd := s.Update(runes("q"))
	if isQuit(cmd) {
		t.Fatal("bare q must not quit")
	}
	got := s.top().(*fakeView).got
	if len(got) == 0 {
		t.Fatal("q should reach the view")
	}
	if km, ok := got[len(got)-1].(tea.KeyMsg); !ok || km.String() != "q" {
		t.Fatalf("last msg = %#v, want key q", got[len(got)-1])
	}
	if !strings.Contains(ansi.Strip(s.hints()), ":q quit") {
		t.Fatalf("hint missing: %q", ansi.Strip(s.hints()))
	}
}

func TestPaletteQuitCommand(t *testing.T) {
	for _, q := range []string{"quit", "q"} {
		s, _ := newTestShell(t, ratelimit.Stats{})
		key(s, runes(":"))
		key(s, runes(q))
		_, cmd := s.Update(tea.KeyMsg{Type: tea.KeyEnter})
		if !isQuit(cmd) {
			t.Fatalf(":%s did not quit", q)
		}
	}
}

func TestCtrlCQuitsWhileCapturing(t *testing.T) {
	s, _ := newTestShell(t, ratelimit.Stats{})
	s.top().(*fakeView).capture = true
	_, cmd := s.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if !isQuit(cmd) {
		t.Fatal("ctrl+c must quit while capturing")
	}
}

func TestPaletteTypoDoesNotQuit(t *testing.T) {
	for _, q := range []string{"u", "ui", "it", "uit", "qu"} {
		s, _ := newTestShell(t, ratelimit.Stats{})
		key(s, runes(":"))
		key(s, runes(q))
		_, cmd := s.Update(tea.KeyMsg{Type: tea.KeyEnter})
		if isQuit(cmd) {
			t.Fatalf(":%s quit the app", q)
		}
	}
}

func writeTestConfig(t *testing.T, ctxs ...config.Context) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	cfg := &config.Config{Contexts: ctxs}
	if len(ctxs) > 0 {
		cfg.CurrentContext = ctxs[0].Name
	}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestShellSwitchContextReplacesDeps(t *testing.T) {
	work := config.Context{Name: "work", Host: "gitlab.company.com", Project: "grp/proj"}
	personal := config.Context{Name: "personal", Host: "gitlab.com"}
	staging := config.Context{Name: "staging", Host: "staging.example.com", Project: "ops/app"}
	cfgPath := writeTestConfig(t, work, personal, staging)
	rec := state.Recent{Path: filepath.Join(t.TempDir(), "recent.json"), Max: 10}

	personalClient := &gitlabtest.Fake{Stats: ratelimit.Stats{Observed: true, Limit: 1000, Remaining: 900}}
	stagingClient := &gitlabtest.Fake{Stats: ratelimit.Stats{Observed: true, Limit: 500, Remaining: 450}}

	var seen []config.Context
	byName := map[string]Deps{
		"personal": {Client: personalClient, CanWrite: true},
		"staging":  {Client: stagingClient, CanWrite: false, Notice: "could not read token scopes; actions disabled"},
	}
	conn := func(_ context.Context, cx config.Context) (Deps, error) {
		seen = append(seen, cx)
		d, ok := byName[cx.Name]
		if !ok {
			return Deps{}, errors.New("unexpected context")
		}
		d.Context, d.Project = cx, cx.Project
		return d, nil
	}

	sub := &fakeSub{}
	s := NewShell(
		Deps{Client: &gitlabtest.Fake{}, Context: work, Project: work.Project, ConfigPath: cfgPath, Recent: rec},
		projectModules(), "pipelines", sub, WithConnector(conn),
	)
	s.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	// Switch to personal (no default project → picker).
	_, cmd := s.Update(SwitchContextMsg{Name: "personal"})
	if !strings.Contains(ansi.Strip(s.View()), "switching to personal…") {
		t.Fatalf("missing switching toast:\n%s", ansi.Strip(s.View()))
	}
	if cmd == nil {
		t.Fatal("SwitchContextMsg returned nil cmd")
	}
	msg := cmd()
	s.Update(msg)

	if len(seen) != 1 || seen[0].Name != "personal" || seen[0].Host != "gitlab.com" {
		t.Fatalf("connector saw %+v", seen)
	}
	if s.deps.Context.Name != "personal" || s.deps.Project != "" || !s.deps.CanWrite {
		t.Fatalf("deps not updated: %+v", s.deps)
	}
	if s.deps.ConfigPath != cfgPath || s.deps.Recent.Path != rec.Path {
		t.Fatalf("ConfigPath/Recent lost: %q / %q", s.deps.ConfigPath, s.deps.Recent.Path)
	}
	wantTopTitle(t, s, "projects", "projects picker when context has no project")
	if got := s.RateLimit(); got.Remaining != 900 {
		t.Fatalf("RateLimit = %+v, want new client stats", got)
	}
	wantViewContains(t, s, "context personal")

	// Switch to staging (has project → pipelines, with scope warning notice).
	_, cmd = s.Update(SwitchContextMsg{Name: "staging"})
	s.Update(cmd())
	if s.deps.Context.Name != "staging" || s.deps.Project != "ops/app" || s.deps.CanWrite {
		t.Fatalf("staging deps = %+v", s.deps)
	}
	wantTopTitle(t, s, "pipelines", "pipelines")
	wantViewContains(t, s, "context staging", "actions disabled")
}

func wantTopTitle(t *testing.T, s *Shell, want, why string) {
	t.Helper()
	if got := s.top().Title(); got != want {
		t.Fatalf("top = %q, want %s", got, why)
	}
}

func wantViewContains(t *testing.T, s *Shell, parts ...string) {
	t.Helper()
	out := ansi.Strip(s.View())
	for _, p := range parts {
		if !strings.Contains(out, p) {
			t.Fatalf("view missing %q:\n%s", p, out)
		}
	}
}

func TestShellSwitchContextError(t *testing.T) {
	work := config.Context{Name: "work", Host: "gitlab.company.com", Project: "grp/proj"}
	broken := config.Context{Name: "broken", Host: "broken.example.com"}
	cfgPath := writeTestConfig(t, work, broken)

	conn := func(_ context.Context, _ config.Context) (Deps, error) {
		return Deps{}, errors.New("token rejected for broken.example.com\nsee README.md#token")
	}

	s := NewShell(
		Deps{Client: &gitlabtest.Fake{}, Context: work, Project: work.Project, ConfigPath: cfgPath},
		projectModules(), "pipelines", &fakeSub{}, WithConnector(conn),
	)
	s.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	_, cmd := s.Update(SwitchContextMsg{Name: "broken"})
	if cmd == nil {
		t.Fatal("SwitchContextMsg returned nil cmd")
	}
	s.Update(cmd())

	if s.deps.Context.Name != "work" || s.deps.Project != "grp/proj" {
		t.Fatalf("deps changed on error: %+v", s.deps)
	}
	if s.top().Title() != "pipelines" {
		t.Fatalf("top changed on error: %q", s.top().Title())
	}
	out := ansi.Strip(s.View())
	if !strings.Contains(out, "token rejected for broken.example.com") {
		t.Fatalf("error toast missing:\n%s", out)
	}
}

func TestShellSwitchContextDropsStaleResult(t *testing.T) {
	work := config.Context{Name: "work", Host: "a.example.com", Project: "g/p"}
	slow := config.Context{Name: "slow", Host: "b.example.com", Project: "g/p"}
	fast := config.Context{Name: "fast", Host: "c.example.com", Project: "g/p"}
	cfgPath := writeTestConfig(t, work, slow, fast)

	conn := func(_ context.Context, cx config.Context) (Deps, error) {
		return Deps{Client: &gitlabtest.Fake{}, Context: cx, Project: cx.Project}, nil
	}
	sub := &fakeSub{}
	s := NewShell(
		Deps{Client: &gitlabtest.Fake{}, Context: work, Project: work.Project, ConfigPath: cfgPath},
		projectModules(), "pipelines", sub, WithConnector(conn),
	)
	s.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	_, slowCmd := s.Update(SwitchContextMsg{Name: "slow"})
	_, fastCmd := s.Update(SwitchContextMsg{Name: "fast"})
	// Fast completes first, then stale slow arrives later.
	s.Update(fastCmd())
	s.Update(slowCmd())

	if s.deps.Context.Name != "fast" {
		t.Fatalf("stale switch overwrote active context: got %q, want fast", s.deps.Context.Name)
	}
	// Verify poller jobs were cleared on switch before re-subscribing.
	sawClear := false
	for _, call := range sub.calls {
		if len(call) == 0 {
			sawClear = true
			break
		}
	}
	if !sawClear {
		t.Fatalf("expected poller subscriptions to be cleared on context switch: %+v", sub.calls)
	}
}

func TestShellSwitchContextDropsOldPollerMessagesSameProject(t *testing.T) {
	ctxA := config.Context{Name: "ctx-a", Host: "a.example.com", Project: "team/app"}
	ctxB := config.Context{Name: "ctx-b", Host: "b.example.com", Project: "team/app"}
	cfgPath := writeTestConfig(t, ctxA, ctxB)

	type dataMsg struct{ from string }
	mods := []Module{{
		Name: "pipelines", Alias: "pl", NeedsProject: true,
		New: func(d Deps) View {
			from := d.Context.Name
			return &fakeView{
				title: "pipelines",
				subs: []poller.Job{{
					Key: poller.Key("pipelines:" + d.Project),
					Fetch: func(context.Context) (tea.Msg, bool, error) {
						return dataMsg{from: from}, false, nil
					},
				}},
			}
		},
	}}
	conn := func(_ context.Context, cx config.Context) (Deps, error) {
		return Deps{Client: &gitlabtest.Fake{}, Context: cx, Project: cx.Project}, nil
	}
	sub := &fakeSub{}
	s := NewShell(
		Deps{Client: &gitlabtest.Fake{}, Context: ctxA, Project: ctxA.Project, ConfigPath: cfgPath},
		mods, "pipelines", sub, WithConnector(conn),
	)
	s.Init()
	oldJob := sub.calls[len(sub.calls)-1][0]
	oldMsg, _, err := oldJob.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	// Switch to ctxB which shares the exact same project path "team/app".
	_, cmd := s.Update(SwitchContextMsg{Name: "ctx-b"})
	s.Update(cmd())

	newView := s.top().(*fakeView)
	before := len(newView.got)
	// Deliver stale data and error from ctxA's subscription after switching.
	s.Update(oldMsg)
	s.Update(poller.ErrMsg{Key: oldJob.Key, Err: errors.New("old boom")})
	if len(newView.got) != before {
		t.Fatalf("stale messages from old context reached new view: %#v", newView.got[before:])
	}

	// Deliver fresh data and error from ctxB's subscription; both must reach newView
	// with the original unwrapped poller key.
	newJob := sub.calls[len(sub.calls)-1][0]
	newMsg, _, err := newJob.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	s.Update(newMsg)
	s.Update(poller.ErrMsg{Key: newJob.Key, Err: errors.New("new boom")})
	got := newView.got[before:]
	if len(got) != 2 {
		t.Fatalf("expected 2 fresh messages, got %#v", got)
	}
	if dm, ok := got[0].(dataMsg); !ok || dm.from != "ctx-b" {
		t.Fatalf("got[0] = %#v, want dataMsg{from: ctx-b}", got[0])
	}
	if em, ok := got[1].(poller.ErrMsg); !ok || em.Key != "pipelines:team/app" {
		t.Fatalf("got[1] = %#v, want ErrMsg with unwrapped key pipelines:team/app", got[1])
	}
}

func TestShellTopBarShowsReadOnlyIndicator(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })

	s, _ := newTestShell(t, ratelimit.Stats{})
	bar := s.topBar()
	if !strings.Contains(ansi.Strip(bar), "[ro]") {
		t.Fatalf("expected [ro] in top bar when CanWrite=false, got %q", ansi.Strip(bar))
	}
	if want := theme.Dim.Render("[ro]"); !strings.Contains(bar, want) {
		t.Fatalf("expected dim [ro] style %q in %q", want, bar)
	}

	s.deps.CanWrite = true
	bar = s.topBar()
	if strings.Contains(ansi.Strip(bar), "[ro]") {
		t.Fatalf("unexpected [ro] in top bar when CanWrite=true: %q", ansi.Strip(bar))
	}
}

func TestShellHintsRendersDisabledDim(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })

	s, _ := newTestShell(t, ratelimit.Stats{})
	s.top().(*fakeView).hints = []Hint{
		{Key: "r", Label: "retry", Disabled: true},
		{Key: "enter", Label: "open"},
	}
	got := s.hints()
	wantDisabled := theme.Dim.Render("r") + " " + theme.Dim.Render("retry")
	if !strings.Contains(got, wantDisabled) {
		t.Fatalf("disabled hint not rendered dim:\nwant %q\ngot  %q", wantDisabled, got)
	}
	if strings.Contains(got, theme.Key.Render("r")) {
		t.Fatalf("disabled hint key must not use theme.Key: %q", got)
	}
	wantEnabled := theme.Key.Render("enter") + " " + theme.Dim.Render("open")
	if !strings.Contains(got, wantEnabled) {
		t.Fatalf("enabled hint not rendered normally:\nwant %q\ngot  %q", wantEnabled, got)
	}
}

func TestReadOnlyToast(t *testing.T) {
	cmd := ReadOnlyToast()
	if cmd == nil {
		t.Fatal("ReadOnlyToast returned nil cmd")
	}
	got := cmd()
	want := ToastMsg{Text: "read-only token (needs api scope)"}
	if got != want {
		t.Fatalf("ReadOnlyToast()() = %#v, want %#v", got, want)
	}
}

func TestShellRefreshMsgRepolls(t *testing.T) {
	s, sub := newTestShell(t, ratelimit.Stats{})
	s.Init()
	before := len(sub.calls)

	s.Update(RefreshMsg{})

	if len(sub.calls) != before+2 {
		t.Fatalf("expected Set(nil) + Set(jobs) on RefreshMsg, got %d new calls: %+v", len(sub.calls)-before, sub.calls[before:])
	}
	if len(sub.calls[before]) != 0 {
		t.Fatalf("first RefreshMsg call must clear subscriptions, got %+v", sub.calls[before])
	}
	republished := sub.calls[before+1]
	if len(republished) != 1 || republished[0].Key != "pl" {
		t.Fatalf("second RefreshMsg call must republish top view subs, got %+v", republished)
	}
}

func TestShellReplaceMsg(t *testing.T) {
	s, sub := newTestShell(t, ratelimit.Stats{})
	s.Update(PushMsg{View: &fakeView{title: "new pipeline"}})
	if len(s.stack) != 2 || s.top().Title() != "new pipeline" {
		t.Fatalf("setup stack = %d top = %q", len(s.stack), s.top().Title())
	}

	graph := &fakeView{title: "#99", subs: []poller.Job{{Key: "graph:99"}}}
	s.Update(ReplaceMsg{View: graph})
	if len(s.stack) != 2 {
		t.Fatalf("stack depth = %d, want 2", len(s.stack))
	}
	if s.top().Title() != "#99" {
		t.Fatalf("top = %q, want #99", s.top().Title())
	}
	if graph.inits != 1 {
		t.Fatalf("replaced view inits = %d, want 1", graph.inits)
	}
	last := sub.calls[len(sub.calls)-1]
	if len(last) != 1 || last[0].Key != "graph:99" {
		t.Fatalf("subscriptions after ReplaceMsg = %+v", last)
	}

	// Pressing esc from #99 must return directly to pipelines, skipping the replaced form.
	key(s, tea.KeyMsg{Type: tea.KeyEsc})
	if len(s.stack) != 1 || s.top().Title() != "pipelines" {
		t.Fatalf("after esc: stack=%d top=%q, want 1/pipelines", len(s.stack), s.top().Title())
	}
}

func TestShellPopMsg(t *testing.T) {
	s, sub := newTestShell(t, ratelimit.Stats{})
	root := s.top().(*fakeView)
	s.Update(PushMsg{View: &fakeView{title: "new pipeline", capture: true}})
	if len(s.stack) != 2 {
		t.Fatalf("stack = %d, want 2", len(s.stack))
	}

	s.Update(PopMsg{})
	if len(s.stack) != 1 || s.top().Title() != "pipelines" {
		t.Fatalf("after PopMsg: stack=%d top=%q, want 1/pipelines", len(s.stack), s.top().Title())
	}
	if root.inits != 0 {
		t.Fatalf("PopMsg must not re-init underlying view, inits=%d", root.inits)
	}
	last := sub.calls[len(sub.calls)-1]
	if len(last) != 1 || last[0].Key != "pl" {
		t.Fatalf("subscriptions after PopMsg = %+v", last)
	}

	// PopMsg on a 1-element stack is a no-op.
	s.Update(PopMsg{})
	if len(s.stack) != 1 {
		t.Fatalf("PopMsg emptied root stack: %d", len(s.stack))
	}
}

func TestBackMsgAtRootReturnsToStartModule(t *testing.T) {
	mods := []Module{
		{Name: "a", New: func(Deps) View { return &fakeView{title: "a"} }},
		{Name: "b", New: func(Deps) View { return &fakeView{title: "b"} }},
	}
	s := NewShell(Deps{}, mods, "a", nil)
	s.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	s.stack = []View{&fakeView{title: "b"}}
	s.Update(BackMsg{})
	if len(s.stack) != 1 || s.top().Title() != "a" {
		t.Fatalf("top = %q len %d", s.top().Title(), len(s.stack))
	}
	s.stack = []View{&fakeView{title: "a"}, &fakeView{title: "b"}}
	s.Update(BackMsg{})
	if len(s.stack) != 1 || s.top().Title() != "a" {
		t.Fatalf("pop: top = %q len %d", s.top().Title(), len(s.stack))
	}
}

type summaryFakeView struct {
	fakeView
	summary string
}

func (f *summaryFakeView) Update(m tea.Msg) (View, tea.Cmd) {
	f.got = append(f.got, m)
	return f, nil
}

func (f *summaryFakeView) Summary(width int) string {
	return ansi.Truncate(f.summary, width, "")
}

var _ Summarizer = (*summaryFakeView)(nil)

func TestTopBarProjectTwoTone(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })

	s, _ := newTestShell(t, ratelimit.Stats{})
	s.deps.Context.Host = "gitlab.com"
	s.deps.Project = "acme/shop/shop-api"
	s.Update(tea.WindowSizeMsg{Width: 140, Height: 30})

	bar := s.topBar()
	plain := ansi.Strip(bar)
	if !strings.Contains(plain, "gitlab.com / acme/shop/shop-api") {
		t.Fatalf("missing host/group/name in top bar: %q", plain)
	}
	wantHost := theme.Dim.Render("gitlab.com")
	wantSlash := theme.Border.Render(" / ")
	wantGroup := theme.Dim.Render("acme/shop/")
	wantName := lipgloss.NewStyle().Bold(true).Render("shop-api")
	wantFull := wantHost + wantSlash + wantGroup + wantName
	if !strings.Contains(bar, wantFull) {
		t.Fatalf("project two-tone segments wrong\nwant substring %q\ngot  %q", wantFull, bar)
	}
}

func TestTopBarAPIGauge(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })

	t.Run("full", func(t *testing.T) {
		s, _ := newTestShell(t, ratelimit.Stats{Observed: true, Limit: 100, Remaining: 96})
		bar := s.topBar()
		plain := ansi.Strip(bar)
		if !strings.Contains(plain, "⟳ 5s   API ▰▰▰▰▰▱ 96/100") {
			t.Fatalf("full gauge mismatch: %q", plain)
		}
		if !strings.Contains(bar, theme.OK.Render("▰▰▰▰▰")) {
			t.Fatalf("expected OK filled cells in %q", bar)
		}
		if !strings.Contains(bar, theme.Dim.Render("▱")) {
			t.Fatalf("expected Dim empty cell in %q", bar)
		}
		if !strings.Contains(bar, theme.Dim.Render("/100")) {
			t.Fatalf("expected Dim /100 in %q", bar)
		}
	})

	t.Run("half", func(t *testing.T) {
		s, _ := newTestShell(t, ratelimit.Stats{Observed: true, Limit: 100, Remaining: 50})
		bar := s.topBar()
		plain := ansi.Strip(bar)
		if !strings.Contains(plain, "API ▰▰▰▱▱▱ 50/100") {
			t.Fatalf("half gauge mismatch: %q", plain)
		}
		if !strings.Contains(bar, theme.Warn.Render("▰▰▰")) {
			t.Fatalf("expected Warn filled cells at <=50%% in %q", bar)
		}
	})

	t.Run("unobserved", func(t *testing.T) {
		s, _ := newTestShell(t, ratelimit.Stats{})
		plain := ansi.Strip(s.topBar())
		if !strings.Contains(plain, "⟳ 5s   API —") {
			t.Fatalf("unobserved gauge mismatch: %q", plain)
		}
	})
}

func TestCrumbTrail(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })

	s, _ := newTestShell(t, ratelimit.Stats{})
	s.Update(tea.WindowSizeMsg{Width: 118, Height: 30})

	// 1 level: single title, no duplicate title and no old <...> crumbs.
	line1 := ansi.Strip(s.crumb())
	if strings.Count(line1, "pipelines") != 1 {
		t.Fatalf("1-level crumb should show pipelines once, got %q", line1)
	}
	if strings.Contains(line1, "<pipelines>") {
		t.Fatalf("old <...> crumb still present: %q", line1)
	}

	// 2 levels.
	s.Update(PushMsg{View: &fakeView{title: "#1428"}})
	raw2 := s.crumb()
	line2 := ansi.Strip(raw2)
	if !strings.Contains(line2, "pipelines › #1428") {
		t.Fatalf("2-level trail = %q, want pipelines › #1428", line2)
	}
	if !strings.Contains(raw2, theme.Dim.Render("pipelines")) || !strings.Contains(raw2, theme.Accent.Bold(true).Render("#1428")) {
		t.Fatalf("2-level styling wrong: %q", raw2)
	}

	// 4 levels.
	s.Update(PushMsg{View: &fakeView{title: "test-job"}})
	s.Update(PushMsg{View: &fakeView{title: "log"}})
	line4 := ansi.Strip(s.crumb())
	if !strings.Contains(line4, "pipelines › #1428 › test-job › log") {
		t.Fatalf("4-level trail = %q", line4)
	}

	// Overflow ellipsis when trail exceeds half the width.
	s.Update(tea.WindowSizeMsg{Width: 80, Height: 30})
	s.stack = []View{
		&fakeView{title: "pipelines"},
		&fakeView{title: "very-long-pipeline-1234567890"},
		&fakeView{title: "another-very-long-job-name"},
		&fakeView{title: "log-tail"},
	}
	overflow := ansi.Strip(s.crumb())
	if !strings.Contains(overflow, "… › ") {
		t.Fatalf("expected leading ellipsis on overflow, got %q", overflow)
	}
	if !strings.Contains(overflow, "log-tail") {
		t.Fatalf("top title missing after ellipsis: %q", overflow)
	}
	if strings.Contains(overflow, "pipelines") {
		t.Fatalf("oldest title should have been dropped: %q", overflow)
	}
	if w := ansi.StringWidth(overflow); w > 80 {
		t.Fatalf("overflow crumb width %d > 80: %q", w, overflow)
	}
}

func TestCrumbSummaryFromView(t *testing.T) {
	s, _ := newTestShell(t, ratelimit.Stats{})
	s.Update(tea.WindowSizeMsg{Width: 118, Height: 30})
	s.Update(PushMsg{View: &summaryFakeView{
		fakeView: fakeView{title: "#42"},
		summary:  "main · a1b2c3d4 · ✓ passed 1m23s",
	}})
	line := ansi.Strip(s.crumb())
	if !strings.Contains(line, "pipelines › #42") {
		t.Fatalf("missing trail in %q", line)
	}
	if !strings.Contains(line, "main · a1b2c3d4 · ✓ passed 1m23s") {
		t.Fatalf("missing summary in %q", line)
	}
	if w := ansi.StringWidth(line); w > 118 {
		t.Fatalf("crumb line width %d > 118", w)
	}
}

func TestSeparatorSweepWhileBusy(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })
	t.Cleanup(func() { _ = theme.Apply("") })

	s, _ := newTestShell(t, ratelimit.Stats{})
	s.Update(tea.WindowSizeMsg{Width: 118, Height: 30})

	// Idle: separator is all ─, poll indicator is Dim.
	linesIdle := strings.Split(s.View(), "\n")
	if strings.Contains(ansi.Strip(linesIdle[2]), "━") {
		t.Fatalf("separator must not sweep while idle: %q", ansi.Strip(linesIdle[2]))
	}
	if !strings.Contains(s.topBar(), theme.Dim.Render("⟳ 5s")) {
		t.Fatalf("idle poll indicator must be Dim: %q", s.topBar())
	}

	// Busy: separator has 16-cell ━ in Accent that moves across ticks; poll indicator is Running.
	s.Update(poller.ActivityMsg{Key: "pl", Busy: true})
	if !strings.Contains(s.topBar(), theme.StatusStyle(model.StatusRunning).Render("⟳ 5s")) {
		t.Fatalf("busy poll indicator must use Running style: %q", s.topBar())
	}
	rawSep0 := strings.Split(s.View(), "\n")[2]
	if !strings.Contains(rawSep0, theme.Accent.Render(strings.Repeat("━", 16))) {
		t.Fatalf("busy sep0 missing Accent 16-cell sweep: %q", rawSep0)
	}
	sep0 := ansi.Strip(rawSep0)
	pos0 := strings.Index(sep0, strings.Repeat("━", 16))
	if pos0 < 0 || ansi.StringWidth(sep0) != 118 {
		t.Fatalf("busy sep0 missing 16-cell sweep (w=%d): %q", ansi.StringWidth(sep0), sep0)
	}
	s.Update(TickMsg{})
	s.Update(TickMsg{})
	sep2 := ansi.Strip(strings.Split(s.View(), "\n")[2])
	pos2 := strings.Index(sep2, strings.Repeat("━", 16))
	if pos2 <= pos0 {
		t.Fatalf("sweep did not advance: pos0=%d pos2=%d", pos0, pos2)
	}

	// Theme check under tech-innovation and widths 80, 118, 200.
	if err := theme.Apply("tech-innovation"); err != nil {
		t.Fatal(err)
	}
	for _, w := range []int{80, 118, 200} {
		s.Update(tea.WindowSizeMsg{Width: w, Height: 30})
		for _, l := range strings.Split(s.View(), "\n") {
			if lw := ansi.StringWidth(l); lw > w {
				t.Fatalf("width %d: line exceeds width (%d): %q", w, lw, l)
			}
		}
	}

	// Idle again after Busy:false.
	s.Update(poller.ActivityMsg{Key: "pl", Busy: false})
	sepDone := ansi.Strip(strings.Split(s.View(), "\n")[2])
	if strings.Contains(sepDone, "━") {
		t.Fatalf("separator still sweeping after Busy:false: %q", sepDone)
	}
}

func TestShellRaiseMsgPopsToOwner(t *testing.T) {
	s, _ := newTestShell(t, ratelimit.Stats{})
	s.Update(PushMsg{View: &fakeView{title: "mid", subs: []poller.Job{{Key: "mid-key"}}}})
	s.Update(PushMsg{View: &fakeView{title: "top"}})
	if len(s.stack) != 3 {
		t.Fatalf("stack = %d", len(s.stack))
	}
	s.Update(RaiseMsg{Key: fenceKey(s.ctxGen, "mid-key")})
	if len(s.stack) != 2 || s.top().Title() != "mid" {
		t.Fatalf("stack = %d top = %q", len(s.stack), s.top().Title())
	}
	s.Update(RaiseMsg{Key: fenceKey(s.ctxGen, "pl")})
	if len(s.stack) != 1 || s.top().Title() != "pipelines" {
		t.Fatalf("stack = %d top = %q", len(s.stack), s.top().Title())
	}
}

func TestShellRaiseMsgNotOnStack(t *testing.T) {
	s, _ := newTestShell(t, ratelimit.Stats{})
	s.Update(PushMsg{View: &fakeView{title: "top"}})
	s.Update(RaiseMsg{Key: fenceKey(s.ctxGen, "gone")})
	if len(s.stack) != 2 {
		t.Fatalf("stack = %d, want unchanged", len(s.stack))
	}
	if !strings.Contains(ansi.Strip(s.View()), "not on the stack") {
		t.Fatalf("missing toast:\n%s", ansi.Strip(s.View()))
	}
}

func TestShellContextSwitchKeepsHistory(t *testing.T) {
	s, _ := newTestShell(t, ratelimit.Stats{})
	hist := &ratelimit.History{}
	snap := func() []poller.JobInfo { return []poller.JobInfo{{Key: "k"}} }
	s.deps.History, s.deps.PollerSnapshot = hist, snap
	s.onContextSwitched(contextSwitchedMsg{deps: Deps{Client: &gitlabtest.Fake{}, Context: config.Context{Name: "other"}}})
	if s.deps.Context.Name != "other" || s.deps.History != hist || s.deps.PollerSnapshot == nil || len(s.deps.PollerSnapshot()) != 1 {
		t.Fatalf("deps lost History/PollerSnapshot: %+v", s.deps)
	}
}

// ownedResult is a command result that is not a shell message.
type ownedResult struct{ n int }

// cmdView returns a command from Update, so its result is owned by the view.
type cmdView struct {
	fakeView
	results []ownedResult
}

func (c *cmdView) Update(m tea.Msg) (View, tea.Cmd) {
	if r, ok := m.(ownedResult); ok {
		c.results = append(c.results, r)
	}
	if s, ok := m.(string); ok && s == "go" {
		return c, func() tea.Msg { return ownedResult{1} }
	}
	return c, nil
}

func ownedShell(t *testing.T) (*Shell, *cmdView) {
	t.Helper()
	s, _ := newTestShell(t, ratelimit.Stats{})
	a := &cmdView{fakeView: fakeView{title: "a"}}
	s.setStack([]View{a}, false)
	return s, a
}

func TestShellOwnedResultReachesBuriedView(t *testing.T) {
	s, a := ownedShell(t)
	cmd := s.forward("go")
	b := &fakeView{title: "b"}
	s.Update(PushMsg{View: b})
	s.Update(cmd())
	if len(b.got) != 0 && containsOwned(b.got) {
		t.Fatalf("top view got the buried view's result: %v", b.got)
	}
	s.Update(PopMsg{})
	if len(a.results) != 1 || a.results[0].n != 1 {
		t.Fatalf("buried view results = %v", a.results)
	}
}

func containsOwned(msgs []tea.Msg) bool {
	for _, m := range msgs {
		if _, ok := m.(ownedResult); ok {
			return true
		}
	}
	return false
}

func TestShellOwnedResultDroppedWhenOwnerPopped(t *testing.T) {
	s, a := ownedShell(t)
	b := &fakeView{title: "b"}
	s.Update(PushMsg{View: b})
	cmd := ownCmd(b, func() tea.Msg { return ownedResult{2} })
	s.Update(PopMsg{})
	s.Update(cmd())
	if containsOwned(a.got) || len(a.results) != 0 || containsOwned(b.got) {
		t.Fatalf("result of a popped view was delivered: a=%v b=%v", a.results, b.got)
	}
}

func TestShellOwnedBatchUnwrapped(t *testing.T) {
	s, a := ownedShell(t)
	batch := tea.Batch(
		func() tea.Msg { return ownedResult{1} },
		nil,
		func() tea.Msg { return ToastMsg{Text: "hi"} },
	)
	cmd := ownCmd(a, batch)
	bm, ok := cmd().(tea.BatchMsg)
	if !ok || len(bm) != 2 {
		t.Fatalf("batch = %#v, want 2 wrapped commands", bm)
	}
	s.Update(PushMsg{View: &fakeView{title: "b"}})
	for _, c := range bm {
		s.Update(c())
	}
	if len(a.results) != 1 {
		t.Fatalf("batched result not delivered to its owner: %v", a.results)
	}
	if s.toast != "hi" {
		t.Fatalf("shell message inside a batch was not handled: toast=%q", s.toast)
	}
	if ownCmd(a, nil) != nil {
		t.Fatal("nil command must stay nil")
	}
	if _, ok := ownCmd(a, tea.Quit)().(tea.QuitMsg); !ok {
		t.Fatal("QuitMsg must pass through unwrapped")
	}
}

func TestShellOwnedResultDroppedWhenOwnerReplaced(t *testing.T) {
	s, a := ownedShell(t)
	cmd := s.forward("go")
	b := &cmdView{fakeView: fakeView{title: "b"}}
	s.Update(ReplaceMsg{View: b})
	s.Update(cmd())
	if len(a.results) != 0 || len(b.results) != 0 {
		t.Fatalf("result of a replaced view was delivered: a=%v b=%v", a.results, b.results)
	}
}

func TestShellOwnedTwoInstancesSameType(t *testing.T) {
	s, a1 := ownedShell(t)
	cmd1 := s.forward("go")
	a2 := &cmdView{fakeView: fakeView{title: "a2"}}
	s.Update(PushMsg{View: a2})
	cmd2 := s.forward("go")
	s.Update(cmd1())
	if len(a1.results) != 1 || len(a2.results) != 0 {
		t.Fatalf("cmd1 misrouted: a1=%v a2=%v", a1.results, a2.results)
	}
	s.Update(cmd2())
	if len(a1.results) != 1 || len(a2.results) != 1 {
		t.Fatalf("cmd2 misrouted: a1=%v a2=%v", a1.results, a2.results)
	}
}

func TestShellOwnedNestedBatch(t *testing.T) {
	s, a := ownedShell(t)
	inner := tea.Batch(func() tea.Msg { return ownedResult{1} }, func() tea.Msg { return ownedResult{2} })
	outer := tea.Batch(inner, func() tea.Msg { return ownedResult{3} })
	var run func(c tea.Cmd)
	run = func(c tea.Cmd) {
		switch m := c().(type) {
		case tea.BatchMsg:
			for _, sub := range m {
				run(sub)
			}
		default:
			s.Update(m)
		}
	}
	run(ownCmd(a, outer))
	if len(a.results) != 3 {
		t.Fatalf("nested batch results = %v, want 3", a.results)
	}
}

func TestShellOwnedShellMsgFromBuriedView(t *testing.T) {
	s, a := ownedShell(t)
	s.Update(PushMsg{View: &fakeView{title: "b"}})
	s.Update(ownedMsg{owner: a, msg: ToastMsg{Text: "from a"}})
	if s.toast != "from a" {
		t.Fatalf("toast = %q", s.toast)
	}
	sub := &fakeSub{}
	s.sub = sub
	s.Update(ownedMsg{owner: s.top(), msg: RefreshMsg{}})
	if len(sub.calls) == 0 {
		t.Fatal("RefreshMsg from the top view was not handled")
	}
	if len(a.results) != 0 {
		t.Fatalf("shell messages leaked to the owner: %v", a.results)
	}
}

// valueView is not comparable; routing must not panic on it.
type valueView struct{ list []int }

func (v valueView) Init() tea.Cmd        { return nil }
func (v valueView) CapturingInput() bool { return false }
func (v valueView) Update(tea.Msg) (View, tea.Cmd) {
	return v, func() tea.Msg { return ownedResult{9} }
}
func (v valueView) View(_, _ int) string        { return "v" }
func (v valueView) Title() string               { return "v" }
func (v valueView) Hints() []Hint               { return nil }
func (v valueView) Subscriptions() []poller.Job { return nil }

func TestShellOwnedNonComparableViewNoPanic(t *testing.T) {
	s, _ := newTestShell(t, ratelimit.Stats{})
	s.setStack([]View{valueView{}}, false)
	cmd := s.forward("x")
	m := cmd()
	if o, ok := m.(ownedMsg); !ok || o.msg != (ownedResult{9}) {
		t.Fatalf("cmd result = %#v", m)
	}
	// Fallback: the result is delivered to the top view; its next command is again owned.
	_, next := s.Update(m)
	if next == nil {
		t.Fatal("result was not delivered to the value view")
	}
}

func TestShellOwnedSequenceChildReachesBuriedOwner(t *testing.T) {
	s, a := ownedShell(t)
	cmd := ownCmd(a, tea.Sequence(func() tea.Msg { return ownedResult{5} }, func() tea.Msg { return ownedResult{6} }))
	s.Update(PushMsg{View: &fakeView{title: "b"}})
	seq := cmd()
	if _, ok := seq.(ownedMsg); ok {
		t.Fatalf("sequence was wrapped whole: %#v", seq)
	}
	rv := reflect.ValueOf(seq)
	if rv.Kind() != reflect.Slice || rv.Len() != 2 {
		t.Fatalf("sequence = %#v", seq)
	}
	child := rv.Index(0).Interface().(tea.Cmd)
	s.Update(child())
	if len(a.results) != 1 || a.results[0].n != 5 {
		t.Fatalf("buried owner results = %v", a.results)
	}
}

func TestShellBuriedRefreshIgnored(t *testing.T) {
	s, a := ownedShell(t)
	sub := &fakeSub{}
	s.sub = sub
	s.Update(PushMsg{View: &fakeView{title: "b"}})
	n := len(sub.calls)
	s.Update(ownedMsg{owner: a, msg: RefreshMsg{}})
	if len(sub.calls) != n {
		t.Fatal("buried RefreshMsg reset the top view's subscriptions")
	}
}

func TestShellOwnedNavDroppedForNonTopOwner(t *testing.T) {
	navMsgs := []struct {
		name string
		msg  func() tea.Msg
	}{
		{"PushMsg", func() tea.Msg { return PushMsg{View: &fakeView{title: "new"}} }},
		{"PopMsg", func() tea.Msg { return PopMsg{} }},
		{"BackMsg", func() tea.Msg { return BackMsg{} }},
		{"ReplaceMsg", func() tea.Msg { return ReplaceMsg{View: &fakeView{title: "rep"}} }},
	}

	for _, tc := range navMsgs {
		t.Run("buried/"+tc.name, func(t *testing.T) {
			s, a := ownedShell(t)
			b := &fakeView{title: "b"}
			s.Update(PushMsg{View: b})

			s.Update(ownedMsg{owner: a, msg: tc.msg()})
			if len(s.stack) != 2 || s.top() != b {
				t.Fatalf("buried %s mutated stack: len=%d top=%v", tc.name, len(s.stack), s.top())
			}
		})

		t.Run("popped/"+tc.name, func(t *testing.T) {
			s, _ := ownedShell(t)
			b := &fakeView{title: "b"}
			popped := &fakeView{title: "popped"}
			s.Update(PushMsg{View: b})
			s.Update(PushMsg{View: popped})
			s.Update(PopMsg{})

			s.Update(ownedMsg{owner: popped, msg: tc.msg()})
			if len(s.stack) != 2 || s.top() != b {
				t.Fatalf("popped %s mutated stack: len=%d top=%v", tc.name, len(s.stack), s.top())
			}
		})
	}

	t.Run("popped/BackMsg_non_start_root", func(t *testing.T) {
		s, _ := newTestShell(t, ratelimit.Stats{})
		nonStart := &fakeView{title: "merge_requests"}
		popped := &fakeView{title: "popped"}
		s.setStack([]View{nonStart, popped}, false)
		s.Update(PopMsg{})

		s.Update(ownedMsg{owner: popped, msg: BackMsg{}})
		if len(s.stack) != 1 || s.top() != nonStart {
			t.Fatalf("popped BackMsg switched module: len=%d top=%q", len(s.stack), s.top().Title())
		}
	})
}

func TestShellOwnedNavAppliedForTopOwner(t *testing.T) {
	cases := []struct {
		name      string
		setup     func(s *Shell) View
		msg       func() tea.Msg
		wantLen   int
		wantTitle string
	}{
		{
			name: "PushMsg",
			setup: func(s *Shell) View {
				b := &fakeView{title: "b"}
				s.Update(PushMsg{View: b})
				return b
			},
			msg:       func() tea.Msg { return PushMsg{View: &fakeView{title: "c"}} },
			wantLen:   3,
			wantTitle: "c",
		},
		{
			name: "PopMsg",
			setup: func(s *Shell) View {
				b := &fakeView{title: "b"}
				s.Update(PushMsg{View: b})
				return b
			},
			msg:       func() tea.Msg { return PopMsg{} },
			wantLen:   1,
			wantTitle: "a",
		},
		{
			name: "BackMsg",
			setup: func(s *Shell) View {
				b := &fakeView{title: "b"}
				s.Update(PushMsg{View: b})
				return b
			},
			msg:       func() tea.Msg { return BackMsg{} },
			wantLen:   1,
			wantTitle: "a",
		},
		{
			name: "BackMsg_non_start_root",
			setup: func(s *Shell) View {
				mr := &fakeView{title: "merge_requests"}
				s.setStack([]View{mr}, false)
				return mr
			},
			msg:       func() tea.Msg { return BackMsg{} },
			wantLen:   1,
			wantTitle: "pipelines",
		},
		{
			name: "ReplaceMsg",
			setup: func(s *Shell) View {
				b := &fakeView{title: "b"}
				s.Update(PushMsg{View: b})
				return b
			},
			msg:       func() tea.Msg { return ReplaceMsg{View: &fakeView{title: "c"}} },
			wantLen:   2,
			wantTitle: "c",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := ownedShell(t)
			owner := tc.setup(s)
			s.Update(ownedMsg{owner: owner, msg: tc.msg()})
			if len(s.stack) != tc.wantLen || s.top().Title() != tc.wantTitle {
				t.Fatalf("top %s: len=%d top=%q, want len=%d top=%q",
					tc.name, len(s.stack), s.top().Title(), tc.wantLen, tc.wantTitle)
			}
		})
	}
}

func TestShellOwnedTopOnlyNilAndEmptyStack(t *testing.T) {
	t.Run("toast_from_popped_owner_still_applies", func(t *testing.T) {
		s, _ := ownedShell(t)
		popped := &fakeView{title: "popped"}
		s.Update(PushMsg{View: popped})
		s.Update(PopMsg{})

		s.Update(ownedMsg{owner: popped, msg: ToastMsg{Text: "saved"}})
		if s.toast != "saved" {
			t.Fatalf("toast = %q, want saved", s.toast)
		}
	})

	t.Run("nil_owner_drops_top_only_msg", func(t *testing.T) {
		s, _ := ownedShell(t)
		b := &fakeView{title: "b"}
		s.Update(PushMsg{View: b})
		if isTopOwner(b, nil) {
			t.Fatal("isTopOwner(b, nil) must be false")
		}
		s.Update(ownedMsg{owner: nil, msg: PopMsg{}})
		if len(s.stack) != 2 || s.top() != b {
			t.Fatalf("nil owner PopMsg mutated stack: len=%d top=%v", len(s.stack), s.top())
		}
	})

	t.Run("empty_stack_drops_pointer_owner_top_only_msg", func(t *testing.T) {
		s, _ := ownedShell(t)
		stale := &fakeView{title: "stale"}
		s.stack = nil

		for _, msg := range []tea.Msg{
			PushMsg{View: &fakeView{title: "c"}},
			ReplaceMsg{View: &fakeView{title: "c"}},
			BackMsg{},
		} {
			s.Update(ownedMsg{owner: stale, msg: msg})
			if len(s.stack) != 0 {
				t.Fatalf("empty stack mutated by %T: len=%d", msg, len(s.stack))
			}
		}
	})
}

func runOwnedCmd(s *Shell, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	switch m := cmd().(type) {
	case tea.BatchMsg:
		for _, sub := range m {
			runOwnedCmd(s, sub)
		}
	default:
		s.Update(m)
	}
}

func TestShellOwnedNavValueAndNilOwner(t *testing.T) {
	t.Run("value_view_applies_nav_and_buried_pointer_dropped", func(t *testing.T) {
		s, a := ownedShell(t)
		s.Update(PushMsg{View: valueView{}})

		s.Update(ownedMsg{owner: a, msg: PopMsg{}})
		if len(s.stack) != 2 {
			t.Fatalf("buried pointer mutated stack under valueView: len=%d", len(s.stack))
		}

		next := &fakeView{title: "next"}
		s.Update(ownedMsg{owner: valueView{}, msg: PushMsg{View: next}})
		if len(s.stack) != 3 || s.top() != next {
			t.Fatalf("valueView PushMsg failed: len=%d top=%v", len(s.stack), s.top())
		}
	})

	t.Run("nil_owner_drops_non_shell_msg_without_panic", func(t *testing.T) {
		s, a := ownedShell(t)
		s.Update(ownedMsg{owner: nil, msg: ownedResult{7}})
		if len(a.results) != 0 {
			t.Fatalf("nil owner result leaked: %v", a.results)
		}
	})
}

func TestShellOwnedBatchedNavNonTopOwner(t *testing.T) {
	t.Run("popped_owner_keeps_toast_only", func(t *testing.T) {
		s, _ := ownedShell(t)
		s.Update(tea.WindowSizeMsg{Width: 80, Height: 20})
		b := &fakeView{title: "b"}
		popped := &fakeView{title: "popped"}
		s.Update(PushMsg{View: b})
		s.Update(PushMsg{View: popped})
		// Mirrors joblog retry: an async cmd returns tea.BatchMsg{ToastMsg, PushMsg}.
		cmd := ownCmd(popped, func() tea.Msg {
			return tea.BatchMsg{
				func() tea.Msg { return ToastMsg{Text: "retried job"} },
				func() tea.Msg { return PushMsg{View: &fakeView{title: "new-log"}} },
			}
		})
		s.Update(PopMsg{})
		runOwnedCmd(s, cmd)
		if len(s.stack) != 2 || s.top() != b {
			t.Fatalf("popped batch mutated stack: len=%d top=%v", len(s.stack), s.top())
		}
		plain := ansi.Strip(s.View())
		if !strings.Contains(plain, "retried job") || strings.Contains(plain, "new-log") {
			t.Fatalf("rendered view missing toast or leaked pushed view: %q", plain)
		}
	})

	t.Run("buried_owner_keeps_toast_only", func(t *testing.T) {
		s, a := ownedShell(t)
		b := &fakeView{title: "b"}
		cmd := ownCmd(a, tea.Batch(
			func() tea.Msg { return ToastMsg{Text: "created pipeline"} },
			func() tea.Msg { return ReplaceMsg{View: &fakeView{title: "graph"}} },
		))
		s.Update(PushMsg{View: b})
		runOwnedCmd(s, cmd)
		if len(s.stack) != 2 || s.top() != b {
			t.Fatalf("buried batch mutated stack: len=%d top=%v", len(s.stack), s.top())
		}
		if s.toast != "created pipeline" {
			t.Fatalf("toast = %q, want created pipeline", s.toast)
		}
	})
}

func TestShellSwitchContextToleratesOtherProblems(t *testing.T) {
	work := config.Context{Name: "work", Host: "gitlab.com", Project: "g/p"}
	path := filepath.Join(t.TempDir(), "config.yaml")
	raw := "current-context: ghost\ncontexts:\n  - name: work\n    host: gitlab.com\n    project: g/p\n  - name: nohost\n"
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	conn := func(_ context.Context, cx config.Context) (Deps, error) {
		return Deps{Client: &gitlabtest.Fake{}, Context: cx, Project: cx.Project}, nil
	}
	s := NewShell(Deps{Client: &gitlabtest.Fake{}, Context: work, Project: work.Project, ConfigPath: path},
		projectModules(), "pipelines", &fakeSub{}, WithConnector(conn))
	s.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	_, cmd := s.Update(SwitchContextMsg{Name: "work"})
	if m, ok := cmd().(contextSwitchedMsg); !ok || m.err != nil {
		t.Fatalf("switch to a valid context failed: %#v", m)
	}
	_, cmd = s.Update(SwitchContextMsg{Name: "nohost"})
	if m, ok := cmd().(contextSwitchedMsg); !ok || m.err == nil || !strings.Contains(m.err.Error(), "has no host") {
		t.Fatalf("want no-host error, got %#v", m)
	}
}

// assertTerminalSafe fails on any byte that could act on the terminal: C0
// controls other than newline, ESC outside SGR, OSC, raw C1 bytes and
// UTF-8 C1 code points.
func assertTerminalSafe(t *testing.T, out string) {
	t.Helper()
	rest := sgrRE.ReplaceAllString(out, "")
	for _, r := range rest {
		if r == '\n' {
			continue
		}
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) {
			t.Fatalf("control rune %U in output: %q", r, out)
		}
	}
}

var sgrRE = regexp.MustCompile("\x1b\\[[0-9;:]*m")

const hostileText = "\x1b]52;c;ZXZpbA==\x07\x1b]0;PWNED\x07\x1b[2J\x9b2J\u009b\r\u202e\u200bx"

func TestShellViewHostileProjectAndContext(t *testing.T) {
	for _, withDownload := range []bool{false, true} {
		s, _ := newTestShell(t, ratelimit.Stats{})
		s.deps.Project = "grp/" + hostileText
		s.deps.Context = config.Context{Name: "ctx" + hostileText + strings.Repeat("n", 40), Host: "gitlab.com" + hostileText}
		if withDownload {
			m := download.New(t.TempDir(), true, 1<<30)
			s.deps.Downloads = m
			release := startDownloadWith(t, m)
			t.Cleanup(func() { close(release) })
			s.Update(tea.WindowSizeMsg{Width: 80, Height: 30})
		}
		assertTerminalSafe(t, s.View())
	}
}

func TestShellToastHostileContextName(t *testing.T) {
	s, _ := newTestShell(t, ratelimit.Stats{})
	s.onContextSwitched(contextSwitchedMsg{deps: Deps{Client: &gitlabtest.Fake{}, Context: config.Context{Name: "w\u200b" + hostileText}}})
	assertTerminalSafe(t, s.View())
	// A hidden character stays visible as U+FFFD, as in the top bar (Ident, not Text).
	if !strings.Contains(s.toast, "w\ufffd") {
		t.Fatalf("toast %q hides a zero-width character", s.toast)
	}
}

// View titles can carry project paths and server names; the crumb line
// sanitises them.
func TestShellCrumbHostileTitle(t *testing.T) {
	s, _ := newTestShell(t, ratelimit.Stats{})
	s.stack = append(s.stack, &fakeView{title: "p/" + hostileText})
	assertTerminalSafe(t, s.crumb())
}

// Every toast is sanitised at the one place that stores it, whoever built the
// text (a context switch, save-as-default, a view).
func TestShellToastTextIsSanitised(t *testing.T) {
	s, _ := newTestShell(t, ratelimit.Stats{})
	for _, kind := range []toastKind{toastPlain, toastOK, toastFail} {
		s.showToast("switching to b"+hostileText, kind)
		assertTerminalSafe(t, s.View())
	}
	s.Update(ToastMsg{Text: "saved as default for " + hostileText})
	assertTerminalSafe(t, s.View())
}

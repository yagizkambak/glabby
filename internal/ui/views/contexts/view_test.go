package contexts

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

func writeConfig(t *testing.T, current string, ctxs ...config.Context) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	cfg := &config.Config{CurrentContext: current, Contexts: ctxs}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	return path
}

func drain(v *View, cmd tea.Cmd) *View {
	for _, msg := range uitest.Msgs(cmd) {
		nv, next := v.Update(msg)
		v = drain(nv.(*View), next)
	}
	return v
}

func press(v *View, k string) (*View, tea.Cmd) {
	nv, cmd := v.Update(uitest.Key(k))
	return nv.(*View), cmd
}

func newTestView(t *testing.T, cfgPath string, active config.Context) *View {
	t.Helper()
	m := Module()
	if m.Name != "contexts" || m.Alias != "ctx" || m.NeedsProject {
		t.Fatalf("unexpected module metadata: %+v", m)
	}
	v := m.New(ui.Deps{Context: active, ConfigPath: cfgPath}).(*View)
	nv, _ := v.Update(ui.ResizeMsg{Width: 104, Height: 20})
	v = nv.(*View)
	return drain(v, v.Init())
}

func TestContextsListsAndMarksCurrent(t *testing.T) {
	work := config.Context{Name: "work", Host: "gitlab.company.com", Project: "team/api"}
	personal := config.Context{Name: "personal", Host: "gitlab.com"}
	path := writeConfig(t, "personal", work, personal)

	// Session context is "work" even though on-disk current-context is "personal".
	v := newTestView(t, path, work)
	if v.Subscriptions() != nil {
		t.Fatal("contexts view must never poll")
	}
	if v.Title() != "contexts" {
		t.Fatalf("title = %q, want contexts", v.Title())
	}

	out := uitest.Strip(v.View(104, 20))
	for _, want := range []string{"CURRENT", "NAME", "HOST", "PROJECT", "work", "gitlab.company.com", "team/api", "personal", "gitlab.com"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	var workLine, personalLine string
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "work") && strings.Contains(line, "gitlab.company.com") {
			workLine = line
		}
		if strings.Contains(line, "personal") && strings.Contains(line, "gitlab.com") {
			personalLine = line
		}
	}
	if !strings.Contains(workLine, "*") {
		t.Fatalf("active session context not marked with *: %q", workLine)
	}
	if strings.Contains(personalLine, "*") {
		t.Fatalf("non-active context marked with *: %q", personalLine)
	}
}

func TestContextsEnterSendsSwitch(t *testing.T) {
	work := config.Context{Name: "work", Host: "gitlab.company.com", Project: "team/api"}
	personal := config.Context{Name: "personal", Host: "gitlab.com", Project: "me/app"}
	path := writeConfig(t, "work", work, personal)

	v := newTestView(t, path, work)
	v, _ = press(v, "j")
	_, cmd := press(v, "enter")
	if cmd == nil {
		t.Fatal("enter returned nil cmd")
	}
	msg, ok := cmd().(ui.SwitchContextMsg)
	if !ok || msg.Name != "personal" {
		t.Fatalf("got %#v, want SwitchContextMsg{Name: personal}", msg)
	}
}

func TestContextsSaveCurrent(t *testing.T) {
	work := config.Context{Name: "work", Host: "gitlab.company.com", Project: "team/api"}
	personal := config.Context{Name: "personal", Host: "gitlab.com"}
	path := writeConfig(t, "work", work, personal)

	v := newTestView(t, path, work)
	v, _ = press(v, "j")
	_, cmd := press(v, "s")
	if cmd == nil {
		t.Fatal("s returned nil cmd")
	}
	msg, ok := cmd().(ui.ToastMsg)
	if !ok || msg.Text != "saved as current context" {
		t.Fatalf("got %#v, want saved as current context toast", msg)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.CurrentContext != "personal" {
		t.Fatalf("current-context = %q, want personal", cfg.CurrentContext)
	}
}

func TestContextsReloadErrorToasts(t *testing.T) {
	work := config.Context{Name: "work", Host: "gitlab.company.com", Project: "team/api"}
	path := writeConfig(t, "work", work)
	v := newTestView(t, path, work)

	// Corrupt config on disk and press r to reload.
	if err := os.WriteFile(path, []byte(":::bad yaml"), 0o600); err != nil {
		t.Fatal(err)
	}
	v, cmd := press(v, "r")
	if cmd == nil {
		t.Fatal("r returned nil cmd")
	}
	_, toastCmd := v.Update(cmd())
	if toastCmd == nil {
		t.Fatal("expected toast cmd on reload error when items already loaded")
	}
	tm, ok := toastCmd().(ui.ToastMsg)
	if !ok || !strings.Contains(tm.Text, "could not reload") {
		t.Fatalf("got %#v, want reload error toast", tm)
	}
}

func TestContextsSaveCurrentToastReasonFirst(t *testing.T) {
	work := config.Context{Name: "work", Host: "gitlab.company.com"}
	path := writeConfig(t, "work", work)
	v := newTestView(t, path, work)
	if err := os.WriteFile(path, []byte("contexts: [secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, cmd := press(v, "s")
	msg, ok := cmd().(ui.ToastMsg)
	if !ok || !strings.HasPrefix(msg.Text, "config is not valid YAML") || strings.Contains(msg.Text, "secret") {
		t.Fatalf("got %#v", msg)
	}
}

func TestContextsListsDespiteValidationProblem(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	raw := "current-context: ghost\ncontexts:\n  - name: work\n    host: gitlab.com\n"
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	v := newTestView(t, path, config.Context{Name: "work", Host: "gitlab.com"})
	if !strings.Contains(uitest.Strip(v.View(104, 20)), "work") {
		t.Fatal("contexts not listed")
	}
	msg := v.load()()
	nv, cmd := v.Update(msg)
	_ = nv
	toast, ok := cmd().(ui.ToastMsg)
	if !ok || !strings.Contains(toast.Text, "current-context does not exist") {
		t.Fatalf("toast = %#v", toast)
	}
}

func TestContextsWidthsShortAndTheme(t *testing.T) {
	work := config.Context{Name: "work", Host: "gitlab.company.com", Project: "team/very-long-project-path/service"}
	personal := config.Context{Name: "personal", Host: "gitlab.com"}
	path := writeConfig(t, "work", work, personal)
	v := newTestView(t, path, work)

	uitest.ForWidths(t, []int{80, 118, 200}, func(t *testing.T, w int) {
		out := v.View(w, 20)
		uitest.AssertFits(t, out, w, 20)
		plain := uitest.Strip(out)
		if !strings.Contains(plain, "work") || !strings.Contains(plain, "personal") {
			t.Fatalf("width %d missing rows:\n%s", w, plain)
		}
		short := v.View(w, 5)
		uitest.AssertFits(t, short, w, 5)
	})

	uitest.AssertFits(t, v.View(80, 4), 80, 4)

	t.Cleanup(func() { _ = theme.Apply("") })
	if err := theme.Apply("tech-innovation"); err != nil {
		t.Fatal(err)
	}
	themed := v.View(118, 20)
	uitest.AssertFits(t, themed, 118, 20)
	if !strings.Contains(uitest.Strip(themed), "work") {
		t.Fatalf("tech-innovation render missing rows:\n%s", uitest.Strip(themed))
	}
}

func TestContextsLoadErrorRenders(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(":::bad yaml"), 0o600); err != nil {
		t.Fatal(err)
	}
	v := newTestView(t, path, config.Context{Name: "work"})
	if out := uitest.Strip(v.View(104, 20)); !strings.Contains(out, "could not load contexts:") {
		t.Fatalf("missing error line:\n%s", out)
	}
}

func TestContextsNarrowWidths(t *testing.T) {
	work := config.Context{Name: "work", Host: "gitlab.company.com", Project: "team/api"}
	path := writeConfig(t, "work", work)
	loadedView := newTestView(t, path, work)
	unloadedView := Module().New(ui.Deps{Context: work, ConfigPath: path}).(*View)

	uitest.ForWidths(t, []int{1, 2, 3}, func(t *testing.T, w int) {
		for _, h := range []int{3, 20} {
			uitest.AssertFits(t, loadedView.View(w, h), w, h)
			uitest.AssertFits(t, unloadedView.View(w, h), w, h)
		}
	})
}

func TestContextsNeverShowCredentialsInTheHost(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	raw := "contexts:\n  - name: work\n    host: gitlab.com\n  - name: bad\n    host: u:pa55word@evil.example\n"
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	v := newTestView(t, path, config.Context{Name: "work", Host: "gitlab.com"})
	out := uitest.Strip(v.View(104, 20))
	if strings.Contains(out, "pa55word") || !strings.Contains(out, "(invalid host)") {
		t.Fatalf("view:\n%s", out)
	}
}

// Names and projects come from a config file that may be hand-edited or
// shared. The table keeps SGR by design, so the cells must drop it themselves.
func TestContextsHostileConfigTextIsSafe(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	raw := "contexts:\n  - name: work\n    host: gitlab.com\n  - name: \"b\\e[8m\\e]52;c;ZXZpbA==\\a\"\n    host: gitlab.com\n    project: \"g/p\\e[8m\\e[2J\\u202e\"\n"
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	v := newTestView(t, path, config.Context{Name: "work", Host: "gitlab.com"})
	out := v.View(104, 20)
	if strings.Contains(out, "\x1b]") || strings.Contains(out, "\x1b[2J") || strings.Contains(out, "\x1b[8m") || strings.Contains(out, "\u202e") {
		t.Fatalf("escape reached the screen: %q", out)
	}
}

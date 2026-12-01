package themes

import (
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

func newView(t *testing.T, cfgPath string) *View {
	t.Helper()
	t.Cleanup(func() { _ = theme.Apply("") })
	_ = theme.Apply("")
	m := Module()
	if m.Name != "theme" || m.Alias != "th" || m.NeedsProject {
		t.Fatalf("module = %+v", m)
	}
	v := m.New(ui.Deps{ConfigPath: cfgPath}).(*View)
	nv, _ := v.Update(ui.ResizeMsg{Width: 80, Height: 20})
	return nv.(*View)
}

func key(v *View, k string) (*View, []tea.Msg) {
	nv, cmd := v.Update(uitest.Key(k))
	return nv.(*View), uitest.Msgs(cmd)
}

func hasBack(msgs []tea.Msg) bool {
	for _, m := range msgs {
		if _, ok := m.(ui.BackMsg); ok {
			return true
		}
	}
	return false
}

func TestJPreviews(t *testing.T) {
	v := newView(t, "")
	key(v, "j")
	if theme.Current() != theme.Names()[1] {
		t.Fatalf("current = %q", theme.Current())
	}
}

func TestEscReverts(t *testing.T) {
	v := newView(t, "")
	v, _ = key(v, "j")
	v, _ = key(v, "j")
	_, msgs := key(v, "esc")
	if theme.Current() != theme.Default || !hasBack(msgs) {
		t.Fatalf("current = %q back=%v", theme.Current(), hasBack(msgs))
	}
}

func TestEnterKeeps(t *testing.T) {
	v := newView(t, "")
	v, _ = key(v, "j")
	_, msgs := key(v, "enter")
	if theme.Current() != theme.Names()[1] || !hasBack(msgs) {
		t.Fatalf("current = %q back=%v", theme.Current(), hasBack(msgs))
	}
}

func TestSaveWritesConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := (&config.Config{CurrentContext: "w", Contexts: []config.Context{{Name: "w", Host: "gitlab.com"}}}).Save(path); err != nil {
		t.Fatal(err)
	}
	v := newView(t, path)
	v, _ = key(v, "j")
	_, msgs := key(v, "s")
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Theme != theme.Names()[1] || len(cfg.Contexts) != 1 || theme.Current() != cfg.Theme {
		t.Fatalf("cfg = %+v current=%q", cfg, theme.Current())
	}
	if !hasBack(msgs) {
		t.Error("expected BackMsg after save")
	}
}

func TestCurrentRowMarked(t *testing.T) {
	v := newView(t, "")
	out := uitest.Strip(v.View(80, 20))
	var marked []string
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "*") {
			marked = append(marked, l)
		}
	}
	if len(marked) != 1 || !strings.Contains(marked[0], theme.Default) {
		t.Fatalf("marked rows = %q", marked)
	}
	v, _ = key(v, "j")
	out = uitest.Strip(v.View(80, 20))
	if !strings.Contains(out, "*") {
		t.Fatal("no marker after move")
	}
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "*") && !strings.Contains(l, theme.Default) {
			t.Fatalf("marker must stay on the opening theme: %q", l)
		}
	}
}

func TestRenderFitsWidth(t *testing.T) {
	v := newView(t, "")
	uitest.ForWidths(t, []int{80, 118, 200}, func(t *testing.T, w int) {
		out := v.View(w, 20)
		uitest.AssertFits(t, out, w, 20)
		if !strings.Contains(uitest.Strip(out), theme.Default) {
			t.Fatalf("width %d missing default row:\n%s", w, uitest.Strip(out))
		}
		uitest.AssertFits(t, v.View(w, 5), w, 5)
	})
	for _, w := range []int{40, 20} {
		uitest.AssertFits(t, v.View(w, 20), w, 20)
	}
	uitest.AssertFits(t, v.View(80, 4), 80, 4)

	t.Cleanup(func() { _ = theme.Apply("") })
	if err := theme.Apply("tech-innovation"); err != nil {
		t.Fatal(err)
	}
	themed := v.View(118, 20)
	uitest.AssertFits(t, themed, 118, 20)
	if !strings.Contains(uitest.Strip(themed), "tech-innovation") {
		t.Fatalf("tech-innovation render missing theme row:\n%s", uitest.Strip(themed))
	}
}

func TestSaveWithoutConfigPathToasts(t *testing.T) {
	v := newView(t, "")
	_, msgs := key(v, "s")
	found := false
	for _, m := range msgs {
		if tm, ok := m.(ui.ToastMsg); ok && tm.Text == "no config file to save to" {
			found = true
		}
	}
	if !found {
		t.Fatalf("msgs = %#v", msgs)
	}
}

func TestLastThemeVisibleOnShortTerminal(t *testing.T) {
	v := newView(t, "")
	key(v, "G")
	out := uitest.Strip(v.View(80, 15))
	last := theme.Names()[len(theme.Names())-1]
	if !strings.Contains(out, "▌   "+last) {
		t.Fatalf("%s not visible:\n%s", last, out)
	}
	uitest.AssertFits(t, v.View(80, 15), 80, 15)
}

// At 80x24 the body is short: j must scroll to the last theme, one row at a time.
func TestJScrollsToTheLastTheme(t *testing.T) {
	v := newView(t, "")
	names := theme.Names()
	for i := 1; i < len(names); i++ {
		key(v, "j")
		out := uitest.Strip(v.View(80, 18))
		if !strings.Contains(out, "▌   "+names[i]) {
			t.Fatalf("selected %s not visible after %d j:\n%s", names[i], i, out)
		}
	}
	if out := uitest.Strip(v.View(80, 18)); !strings.Contains(out, names[len(names)-1]) {
		t.Fatalf("last theme missing:\n%s", out)
	}
}

package projects

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/gitlab/gitlabtest"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/state"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

var fixedNow = time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)

var lastQuery string // last query SearchProjects received

func fakeClient() *gitlabtest.Fake {
	return &gitlabtest.Fake{
		ListGroupsFn: func(_ context.Context, parent, _ string) (model.Page[model.Group], error) {
			switch parent {
			case "":
				return model.Page[model.Group]{Items: []model.Group{{ID: 1, FullPath: "acme", Name: "acme"}}}, nil
			case "acme":
				return model.Page[model.Group]{Items: []model.Group{{ID: 2, FullPath: "acme/shop", Name: "shop"}}}, nil
			}
			return model.Page[model.Group]{}, nil
		},
		ListGroupProjectsFn: func(_ context.Context, group, page string) (model.Page[model.Project], error) {
			switch group {
			case "acme":
				return model.Page[model.Project]{Items: []model.Project{
					{ID: 10, FullPath: "acme/site", Name: "site", LastActivity: fixedNow.Add(-3 * time.Hour)},
				}}, nil
			case "acme/shop":
				return model.Page[model.Project]{Items: []model.Project{
					{ID: 11, FullPath: "acme/shop/shop-api", Name: "shop-api", LastActivity: fixedNow.Add(-4 * time.Minute)},
				}}, nil
			case "big":
				if page == "" {
					return model.Page[model.Project]{Items: []model.Project{{ID: 20, FullPath: "big/p1", Name: "p1"}}, Next: "2"}, nil
				}
				return model.Page[model.Project]{Items: []model.Project{{ID: 21, FullPath: "big/p2", Name: "p2"}}}, nil
			}
			return model.Page[model.Project]{}, nil
		},
		SearchProjectsFn: func(_ context.Context, q string) ([]model.Project, error) {
			lastQuery = q
			return []model.Project{{ID: 11, FullPath: "acme/shop/shop-api", Name: "shop-api", LastActivity: fixedNow.Add(-4 * time.Minute)}}, nil
		},
	}
}

func newTestView(t *testing.T, c *gitlabtest.Fake, recent ...string) *View {
	t.Helper()
	rec := state.Recent{Path: filepath.Join(t.TempDir(), "recent.json"), Max: 10}
	for i := len(recent) - 1; i >= 0; i-- {
		if err := rec.Add("work", recent[i]); err != nil {
			t.Fatal(err)
		}
	}
	d := ui.Deps{Client: c, Context: config.Context{Name: "work", Host: "gitlab.com"}, Recent: rec}
	v := newView(d, func() time.Time { return fixedNow })
	v.debounce = 0
	nv, _ := v.Update(ui.ResizeMsg{Width: 104, Height: 20})
	v = nv.(*View)
	v = drain(v, v.Init())
	return v
}

// drain runs cmd (and batched/follow-up commands) feeding every message back.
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

func do(v *View, keys ...string) *View {
	for _, k := range keys {
		var cmd tea.Cmd
		v, cmd = press(v, k)
		v = drain(v, cmd)
	}
	return v
}

func typeText(v *View, s string) *View {
	for _, r := range s {
		v = do(v, string(r))
	}
	return v
}

func screen(v *View) string { return uitest.Strip(v.View(104, 20)) }

func TestPickerRootShowsRecentThenGroups(t *testing.T) {
	v := newTestView(t, fakeClient(), "acme/web/recent-one")
	out := screen(v)
	ri, gi := strings.Index(out, "recent-one"), strings.Index(out, "acme/")
	if ri < 0 || gi < 0 || ri > gi {
		t.Fatalf("recent must precede groups:\n%s", out)
	}
	if v.Title() != "projects" {
		t.Fatalf("title = %q", v.Title())
	}
}

func TestPickerDescendAndUp(t *testing.T) {
	c := fakeClient()
	v := newTestView(t, c)
	v = do(v, "enter")
	if v.Title() != "projects › acme" {
		t.Fatalf("title = %q", v.Title())
	}
	out := screen(v)
	gi, pi := strings.Index(out, "▸ shop/"), strings.Index(out, "site")
	if gi < 0 || pi < 0 || gi > pi {
		t.Fatalf("subgroups must precede projects:\n%s", out)
	}
	v = do(v, "enter")
	if v.Title() != "projects › acme › shop" {
		t.Fatalf("title = %q", v.Title())
	}
	if !strings.Contains(screen(v), "shop-api") {
		t.Fatalf("shop projects missing:\n%s", screen(v))
	}
	v = do(v, "esc")
	v = do(v, "esc")
	if v.Title() != "projects" {
		t.Fatalf("title after up = %q", v.Title())
	}
	before := len(c.CallNames())
	v = do(v, "enter")
	if after := len(c.CallNames()); after != before {
		t.Fatalf("revisiting a level refetched: %d calls", after-before)
	}
	if v.Title() != "projects › acme" {
		t.Fatalf("title = %q", v.Title())
	}
}

func TestPickerEnterOnProjectSwitches(t *testing.T) {
	v := newTestView(t, fakeClient())
	v = do(v, "enter", "j", "j")
	_, cmd := press(v, "enter")
	if got, ok := cmd().(ui.SwitchProjectMsg); !ok || got.Project != "acme/site" {
		t.Fatalf("msg = %#v", got)
	}
}

func TestPickerSearchFindsSubgroupProject(t *testing.T) {
	c := fakeClient()
	v := newTestView(t, c)
	v = do(v, "/")
	if !v.CapturingInput() {
		t.Fatal("search box should capture input")
	}
	v = typeText(v, "g")
	for _, n := range c.CallNames() {
		if n == "SearchProjects" {
			t.Fatal("1-char query must not search")
		}
	}
	v = typeText(v, "i")
	out := screen(v)
	if !strings.Contains(out, "acme/shop/shop-api") {
		t.Fatalf("search result missing:\n%s", out)
	}
	if lastQuery != "gi" {
		t.Fatalf("SearchProjects query = %q, want %q", lastQuery, "gi")
	}
	n := 0
	for _, name := range c.CallNames() {
		if name == "SearchProjects" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("SearchProjects calls = %d, want 1", n)
	}
	v = do(v, "esc")
	if strings.Contains(screen(v), "shop-api") || v.CapturingInput() {
		t.Fatalf("esc must restore the tree:\n%s", screen(v))
	}
}

func TestPickerSearchDropsStaleResults(t *testing.T) {
	v := newTestView(t, fakeClient())
	v = do(v, "/")
	v = typeText(v, "zz")
	nv, _ := v.Update(searchMsg{query: "old", items: []model.Project{{FullPath: "stale/proj", Name: "proj"}}})
	if strings.Contains(screen(nv.(*View)), "stale/proj") {
		t.Fatal("stale search result rendered")
	}
}

func TestPickerPaginatesOnLastRow(t *testing.T) {
	c := fakeClient()
	c.ListGroupsFn = func(_ context.Context, parent, _ string) (model.Page[model.Group], error) {
		if parent == "" {
			return model.Page[model.Group]{Items: []model.Group{{FullPath: "big", Name: "big"}}}, nil
		}
		return model.Page[model.Group]{}, nil
	}
	v := newTestView(t, c)
	v = do(v, "enter")
	if strings.Contains(screen(v), "big/p2") {
		t.Fatal("page 2 loaded too early")
	}
	count := func() int {
		n := 0
		for _, name := range c.CallNames() {
			if name == "ListGroupProjects" {
				n++
			}
		}
		return n
	}
	first := count()
	// cursor is on p1, the last loaded row: moving down onto it fires one fetch.
	v, cmd := press(v, "j")
	v, cmd2 := press(v, "j") // repeated key before the result arrives must not refire
	if cmd == nil || cmd2 != nil {
		t.Fatalf("fetch guard: first=%v second=%v", cmd != nil, cmd2 != nil)
	}
	v = drain(v, cmd)
	if !strings.Contains(screen(v), "big/p2") || count() != first+1 {
		t.Fatalf("page 2 missing or refetched (%d calls)", count()-first)
	}
}

func TestPickerSaveDefault(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	cfg := &config.Config{}
	cfg.Upsert(config.Context{Name: "work", Host: "gitlab.com"})
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	v := newTestView(t, fakeClient())
	v.deps.ConfigPath = path
	v = do(v, "enter", "j", "j")
	_, cmd := press(v, "s")
	toast, ok := cmd().(ui.ToastMsg)
	if !ok || toast.Text != "saved as default for work" {
		t.Fatalf("msg = %#v", toast)
	}
	got, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	cx, _ := got.Get("work")
	if cx.Project != "acme/site" || cx.Host != "gitlab.com" {
		t.Fatalf("context = %+v", cx)
	}
}

func TestPickerRendersRows(t *testing.T) {
	v := newTestView(t, fakeClient(), "acme/web/recent-one")
	v = do(v, "j")
	got := uitest.Strip(v.View(104, 20))
	uitest.Golden(t, "testdata/projects_104.golden", got)
}

func TestPickerWidthsShortAndTheme(t *testing.T) {
	v := newTestView(t, fakeClient(), "acme/web/recent-one")

	uitest.ForWidths(t, []int{80, 118, 200}, func(t *testing.T, w int) {
		out := v.View(w, 20)
		uitest.AssertFits(t, out, w, 20)
		plain := uitest.Strip(out)
		if !strings.Contains(plain, "recent-one") || !strings.Contains(plain, "acme/") {
			t.Fatalf("width %d missing rows:\n%s", w, plain)
		}
		uitest.AssertFits(t, v.View(w, 5), w, 5)
	})

	uitest.AssertFits(t, v.View(80, 4), 80, 4)

	t.Cleanup(func() { _ = theme.Apply("") })
	if err := theme.Apply("tech-innovation"); err != nil {
		t.Fatal(err)
	}
	themed := v.View(118, 20)
	uitest.AssertFits(t, themed, 118, 20)
	if !strings.Contains(uitest.Strip(themed), "recent-one") {
		t.Fatalf("tech-innovation render missing rows:\n%s", uitest.Strip(themed))
	}
}

func TestPickerRetryFailedLevel(t *testing.T) {
	c := fakeClient()
	inner := c.ListGroupsFn
	fail := true
	c.ListGroupsFn = func(ctx context.Context, parent, page string) (model.Page[model.Group], error) {
		if fail {
			return model.Page[model.Group]{}, errors.New("boom 503")
		}
		return inner(ctx, parent, page)
	}
	v := newTestView(t, c)
	if out := screen(v); !strings.Contains(out, "could not load") || strings.Contains(out, "acme/") {
		t.Fatalf("expected load error:\n%s", out)
	}
	fail = false
	v = do(v, "r")
	if out := screen(v); !strings.Contains(out, "▸ acme/") {
		t.Fatalf("retry did not load groups:\n%s", out)
	}
}

func TestPickerNarrowWidths(t *testing.T) {
	loadedView := newTestView(t, fakeClient(), "acme/web/recent-one")
	unloadedView := newView(ui.Deps{Client: fakeClient(), Context: config.Context{Name: "work"}}, func() time.Time { return fixedNow })

	uitest.ForWidths(t, []int{1, 2, 3}, func(t *testing.T, w int) {
		for _, h := range []int{3, 20} {
			uitest.AssertFits(t, loadedView.View(w, h), w, h)
			uitest.AssertFits(t, unloadedView.View(w, h), w, h)
		}
	})
}

// Recent entries come from a local file: SGR in one must not hide its row.
func TestPickerHostileRecentEntry(t *testing.T) {
	v := newTestView(t, fakeClient(), "acme/web/x")
	v.recent = []string{"acme/\x1b[8mhid\x1b]52;c;ZXZpbA==\x07\u202e"}
	out := v.View(118, 20)
	if strings.Contains(out, "\x1b[8m") || strings.Contains(out, "\x1b]") || strings.Contains(out, "\u202e") {
		t.Fatalf("hostile recent entry drawn raw: %q", out)
	}
}

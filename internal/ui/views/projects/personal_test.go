package projects

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/gitlab/gitlabtest"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

var personalProjects = []model.Project{
	{ID: 30, FullPath: "alice/dotfiles", Name: "dotfiles", LastActivity: fixedNow.Add(-48 * time.Hour)},
}

func personalClient() *gitlabtest.Fake {
	c := fakeClient()
	c.CurrentUserFn = func(context.Context) (model.User, error) {
		return model.User{ID: 7, Username: "alice"}, nil
	}
	c.ListUserProjectsFn = func(_ context.Context, id int, page string) (model.Page[model.Project], error) {
		if id != 7 {
			return model.Page[model.Project]{}, errors.New("wrong user id")
		}
		if page == "" {
			return model.Page[model.Project]{Items: personalProjects, Next: "2"}, nil
		}
		return model.Page[model.Project]{Items: []model.Project{{ID: 31, FullPath: "alice/notes", Name: "notes"}}}, nil
	}
	return c
}

func count(c *gitlabtest.Fake, name string) int {
	n := 0
	for _, got := range c.CallNames() {
		if got == name {
			n++
		}
	}
	return n
}

func TestPersonalRowFirstThenOpens(t *testing.T) {
	c := personalClient()
	v := newTestView(t, c, "acme/web/recent-one")
	out := screen(v)
	pi, gi, ri := strings.Index(out, "alice (personal)"), strings.Index(out, "▸ acme/"), strings.Index(out, "↺ recent-one")
	if pi < 0 || pi > gi || pi < ri {
		t.Fatalf("personal row must follow recent and precede groups:\n%s", out)
	}
	if n := len(c.CallNames()); n != 2 || count(c, "ListGroups") != 1 || count(c, "CurrentUser") != 1 {
		t.Fatalf("root requests = %v", c.CallNames())
	}
	v = do(v, "j", "enter") // recent-one, then the personal row
	if v.Title() != "projects › alice (personal)" {
		t.Fatalf("title = %q", v.Title())
	}
	if !strings.Contains(screen(v), "alice/dotfiles") {
		t.Fatalf("personal projects missing:\n%s", screen(v))
	}
	if n := len(c.CallNames()); n != 3 || count(c, "ListUserProjects") != 1 {
		t.Fatalf("requests after opening = %v", c.CallNames())
	}
}

func TestPersonalPagesBackAndSwitch(t *testing.T) {
	c := personalClient()
	v := newTestView(t, c)
	v = do(v, "enter")
	v, cmd := press(v, "j") // dotfiles is the only row, so this fetches page 2
	if cmd == nil {
		t.Fatal("cursor on the last row must fetch the next page")
	}
	v = drain(v, cmd)
	if !strings.Contains(screen(v), "alice/notes") || count(c, "ListUserProjects") != 2 {
		t.Fatalf("page 2 missing (%d fetches):\n%s", count(c, "ListUserProjects"), screen(v))
	}
	v = do(v, "esc")
	before := len(c.CallNames())
	v = do(v, "enter")
	if len(c.CallNames()) != before || v.Title() != "projects › alice (personal)" {
		t.Fatalf("reopening refetched: %v", c.CallNames()[before:])
	}
	_, cmd = press(v, "enter")
	if got, ok := cmd().(ui.SwitchProjectMsg); !ok || got.Project != "alice/dotfiles" {
		t.Fatalf("msg = %#v", got)
	}
}

func TestPersonalRowCannotBeSavedAsDefault(t *testing.T) {
	v := newTestView(t, personalClient())
	_, cmd := press(v, "s")
	if toast, ok := cmd().(ui.ToastMsg); !ok || toast.Text != "select a project to save" {
		t.Fatalf("msg = %#v", cmd())
	}
}

func TestPersonalEmptyAndError(t *testing.T) {
	c := personalClient()
	fail := true
	c.ListUserProjectsFn = func(context.Context, int, string) (model.Page[model.Project], error) {
		if fail {
			return model.Page[model.Project]{}, errors.New("boom 503")
		}
		return model.Page[model.Project]{}, nil
	}
	v := do(newTestView(t, c), "enter")
	if out := screen(v); !strings.Contains(out, "could not load: boom 503") {
		t.Fatalf("expected error:\n%s", out)
	}
	fail = false
	v = do(v, "r")
	if out := screen(v); !strings.Contains(out, "no projects in your personal namespace") {
		t.Fatalf("expected empty state:\n%s", out)
	}
	uitest.CheckScreen(t, v.View)
}

func TestPersonalUserLookupFailureHidesRowUntilRetry(t *testing.T) {
	c := personalClient()
	inner := c.CurrentUserFn
	fail := true
	c.CurrentUserFn = func(ctx context.Context) (model.User, error) {
		if fail {
			return model.User{}, errors.New("boom")
		}
		return inner(ctx)
	}
	v := newTestView(t, c)
	if strings.Contains(screen(v), "personal") || !strings.Contains(screen(v), "acme/") {
		t.Fatalf("failed lookup must leave the tree alone:\n%s", screen(v))
	}
	fail = false
	v = do(v, "r")
	if !strings.Contains(screen(v), "alice (personal)") || count(c, "CurrentUser") != 2 {
		t.Fatalf("retry did not load the user:\n%s", screen(v))
	}
	do(v, "r") // the user is known: no third lookup
	if count(c, "CurrentUser") != 2 {
		t.Fatal("known user refetched")
	}
}

func TestPersonalHostileUsername(t *testing.T) {
	c := personalClient()
	c.CurrentUserFn = func(context.Context) (model.User, error) {
		return model.User{ID: 7, Username: "al\x1b]52;c;ZXZpbA==\x07\u009b31mice\r"}, nil
	}
	v := newTestView(t, c)
	out := v.View(118, 20)
	if uitest.Dirty(out) {
		t.Fatalf("root frame: %q", out)
	}
	v = do(v, "enter")
	if out := v.View(118, 20); uitest.Dirty(out) {
		t.Fatalf("level frame: %q", out)
	}
	if title := v.Title(); strings.ContainsAny(title, "\x1b\x07\r\u009b") {
		t.Fatalf("title %q", title)
	}
}

func TestPersonalLateResultsAfterContextSwitchAreIgnored(t *testing.T) {
	v := newTestView(t, fakeClient()) // no user yet
	nv, _ := v.Update(userMsg{cx: "old", user: model.User{ID: 9, Username: "ghost"}})
	if strings.Contains(screen(nv.(*View)), "ghost") {
		t.Fatal("user of another context rendered")
	}
	v = newTestView(t, personalClient())
	v = do(v, "enter")
	nv, _ = v.Update(projectsMsg{cx: "old", group: personalKey, page: model.Page[model.Project]{Items: []model.Project{{FullPath: "ghost/p", Name: "p"}}}})
	if strings.Contains(screen(nv.(*View)), "ghost/p") {
		t.Fatal("personal projects of another context rendered")
	}
}

func TestPersonalRootWidths(t *testing.T) {
	v := newTestView(t, personalClient(), "acme/web/recent-one")
	uitest.CheckScreen(t, v.View)
	var b strings.Builder
	for _, w := range []int{80, 118, 200} {
		out := v.View(w, 12)
		uitest.AssertFits(t, out, w, 12)
		b.WriteString(uitest.Strip(out) + "\n--\n")
	}
	uitest.Golden(t, "testdata/personal_root.golden", b.String())
}

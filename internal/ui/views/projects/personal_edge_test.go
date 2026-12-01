package projects

import (
	"context"
	"strings"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

func TestPersonalZeroProjectsStillOpensAndGoesBack(t *testing.T) {
	c := personalClient()
	c.ListUserProjectsFn = func(context.Context, int, string) (model.Page[model.Project], error) {
		return model.Page[model.Project]{}, nil
	}
	v := do(newTestView(t, c), "enter")
	if !strings.Contains(screen(v), "no projects in your personal namespace") {
		t.Fatalf("empty state missing:\n%s", screen(v))
	}
	uitest.CheckScreen(t, v.View)
	v = do(v, "esc")
	if v.Title() != "projects" || !strings.Contains(screen(v), "alice (personal)") {
		t.Fatalf("esc from empty personal level:\n%s", screen(v))
	}
}

func TestPersonalEscFromPageTwoGoesToRoot(t *testing.T) {
	v := do(newTestView(t, personalClient()), "enter", "j")
	if !strings.Contains(screen(v), "alice/notes") {
		t.Fatalf("page 2 not loaded:\n%s", screen(v))
	}
	v = do(v, "esc")
	if v.Title() != "projects" {
		t.Fatalf("title = %q", v.Title())
	}
}

func TestPersonalProjectAlsoInRecent(t *testing.T) {
	v := newTestView(t, personalClient(), "alice/dotfiles")
	out := screen(v)
	if strings.Count(out, "↺ dotfiles") != 1 || !strings.Contains(out, "alice (personal)") {
		t.Fatalf("root:\n%s", out)
	}
	v = do(v, "j", "enter") // recent row, then personal row
	out = screen(v)
	if strings.Count(out, "alice/dotfiles") != 1 {
		t.Fatalf("personal level shows the project once:\n%s", out)
	}
	_, cmd := press(v, "enter")
	if got, ok := cmd().(ui.SwitchProjectMsg); !ok || got.Project != "alice/dotfiles" {
		t.Fatalf("msg = %#v", got)
	}
}

func TestPersonalSearchInsideLevelThenEsc(t *testing.T) {
	c := personalClient()
	v := do(newTestView(t, c), "enter")
	v = typeText(do(v, "/"), "shop")
	if !strings.Contains(screen(v), "shop-api") || lastQuery != "shop" {
		t.Fatalf("search results missing:\n%s", screen(v))
	}
	v = do(v, "esc") // clear search
	if v.Title() != "projects › alice (personal)" || !strings.Contains(screen(v), "alice/dotfiles") {
		t.Fatalf("after clearing search: %q\n%s", v.Title(), screen(v))
	}
	if count(c, "ListUserProjects") != 1 {
		t.Fatalf("level refetched: %v", c.CallNames())
	}
}

func TestPersonalUserArrivesLateAfterGroupOpened(t *testing.T) {
	c := personalClient()
	v := newTestView(t, fakeClient()) // user not known yet
	v.deps.Client = c
	v = do(v, "enter") // into acme
	if v.Title() != "projects › acme" {
		t.Fatalf("title = %q", v.Title())
	}
	nv, _ := v.Update(userMsg{cx: "work", user: model.User{ID: 7, Username: "alice"}})
	v = nv.(*View)
	if v.Title() != "projects › acme" || strings.Contains(screen(v), "personal") {
		t.Fatalf("late user must not touch the open group:\n%s", screen(v))
	}
	v = do(v, "esc")
	out := screen(v)
	if !strings.Contains(out, "alice (personal)") || !strings.Contains(out, "▸ acme/") {
		t.Fatalf("root after late user:\n%s", out)
	}
}

// A fresh picker without recent entries (cursor 0) lands on the new personal
// row when the user arrives; any other cursor keeps its row.
func TestPersonalLateUserCursorAtTopLandsOnPersonal(t *testing.T) {
	v := newTestView(t, fakeClient())
	v.meOK = false
	nv, _ := v.Update(userMsg{cx: "work", user: model.User{ID: 7, Username: "alice"}})
	v = nv.(*View)
	r, ok := v.selected()
	if !ok || r.kind != kindPersonal {
		t.Fatalf("cursor at the top must land on the personal row (now %v)", r)
	}
}

func TestPersonalHints80Cols(t *testing.T) {
	v := do(newTestView(t, personalClient()), "enter")
	var pairs [][2]string
	for _, h := range v.Hints() {
		pairs = append(pairs, [2]string{h.Key, h.Label})
	}
	if w := uitest.HintsWidth(pairs); w > 80 {
		t.Fatalf("hints are %d cols", w)
	}
	uitest.ForWidths(t, []int{1, 2, 80, 118, 200}, func(t *testing.T, w int) {
		uitest.AssertFits(t, v.View(w, 3), w, 3)
	})
}

// A cursor below the top of the tree keeps its row when the user arrives late.
func TestPersonalLateUserKeepsCursorBelowTop(t *testing.T) {
	v := newTestView(t, fakeClient(), "acme/web/recent-one")
	v.meOK = false
	v = do(v, "j")
	if r, ok := v.selected(); !ok || r.kind != kindGroup {
		t.Fatalf("setup: cursor not on the group (%v)", r)
	}
	nv, _ := v.Update(userMsg{cx: "work", user: model.User{ID: 7, Username: "alice"}})
	v = nv.(*View)
	if r, ok := v.selected(); !ok || r.kind != kindGroup {
		t.Fatalf("late user moved the cursor off the group (now %v)", r)
	}
}

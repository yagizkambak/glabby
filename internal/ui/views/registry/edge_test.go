package registry

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/gitlab"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/listview"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

// pagedTags answers tags in pages of 20 (the API cap), n tags in all.
func pagedTags(n int) func(string, gitlab.ListTagsOptions) (model.Page[model.ImageTag], error) {
	return func(_ string, o gitlab.ListTagsOptions) (model.Page[model.ImageTag], error) {
		start := 0
		if o.After != "" {
			_, _ = fmt.Sscanf(o.After, "c%d", &start)
		}
		end := min(start+20, n)
		pg := model.Page[model.ImageTag]{}
		for i := start; i < end; i++ {
			pg.Items = append(pg.Items, tag(fmt.Sprintf("t%03d", i), digestA, "image", 1, "", 0))
		}
		if end < n {
			pg.Next = fmt.Sprintf("c%d", end)
		}
		return pg, nil
	}
}

func TestEdgeTagsPagingPast20(t *testing.T) {
	h := newHarness(t, true)
	h.answerTags = pagedTags(45)
	h.open()
	// repository with an unknown tag count: Tags is 0.
	r, _ := h.v.list.Selected()
	r.Tags = 0
	tg := newTags(h.v.deps, r, h.v.now)
	h.View = tg
	h.Open()
	if out := h.Screen(118, 25); !strings.Contains(out, "20+ tags") {
		t.Errorf("first page, more expected:\n%s", out)
	}
	h.Press("G")
	if n := len(tg.list.Pager.Items); n != 40 {
		t.Fatalf("after one page: %d rows", n)
	}
	h.Press("G")
	if n := len(tg.list.Pager.Items); n != 45 {
		t.Fatalf("after two pages: %d rows", n)
	}
	out := h.Screen(118, 25)
	if !strings.Contains(out, " 45 tags") || strings.Contains(out, "45+") {
		t.Errorf("count line at the end:\n%s", out)
	}
	if got := tg.Summary(60); !strings.Contains(ansi.Strip(got), "45 tags") {
		t.Errorf("summary %q", got)
	}
	h.Press("G")
	if n := len(h.tagReqs()); n != 3 {
		t.Errorf("no request past the last page: %d", n)
	}
}

func TestEdgeKnownCountPartialLoad(t *testing.T) {
	h := newHarness(t, true)
	h.answerTags = pagedTags(45)
	h.open() // shop-api has 148 tags
	tg := h.tagsScreen()
	if out := h.Screen(118, 25); !strings.Contains(out, " 20 of 148 tags") {
		t.Errorf("known count:\n%s", out)
	}
	_ = tg
}

func TestEdgeZeroAndNegativeCounts(t *testing.T) {
	for _, n := range []int{0, -5} {
		h := newHarness(t, true)
		h.answerRepos = func(model.Scope, string, string) (model.Page[model.ImageRepository], error) {
			return model.Page[model.ImageRepository]{Total: -3, Items: []model.ImageRepository{repo(1, "x", loc, n, "", 0)}}, nil
		}
		h.open()
		out := h.Screen(118, 19)
		if strings.Contains(out, "-5") || strings.Contains(out, "-3") {
			t.Errorf("negative count shown:\n%s", out)
		}
		tg := h.tagsScreen()
		_ = tg
		if out := h.Screen(118, 19); strings.Contains(out, "-5") {
			t.Errorf("negative count in tags:\n%s", out)
		}
	}
}

func TestEdgeSortWhileLoading(t *testing.T) {
	h := newHarness(t, true)
	tg := h.tagsScreen()
	first := h.Hold("s")
	second := h.Hold("s")
	third := h.Hold("s")
	h.Deliver(second...)
	h.Deliver(first...)
	h.Deliver(third...)
	if tg.list.Ask.Filter != sortName || len(tg.list.Pager.Items) != 4 {
		t.Errorf("ask %+v rows %d", tg.list.Ask, len(tg.list.Pager.Items))
	}
	if tg.list.Pager.Loading {
		t.Error("still loading")
	}
}

func TestEdgeSearchEscSort(t *testing.T) {
	h := newHarness(t, true)
	tg := h.tagsScreen()
	h.Press("/")
	h.Type("2.1")
	h.Press("enter")
	h.Press("esc")
	if tg.list.Ask.Query != "" {
		t.Fatalf("esc keeps the query: %+v", tg.list.Ask)
	}
	h.Press("s")
	reqs := h.tagReqs()
	last := reqs[len(reqs)-1].Opt
	if last.Name != "" || !last.ByName {
		t.Errorf("sort after esc asked %+v", last)
	}
	// esc inside the box (not applied) also leaves the view usable.
	h.Press("/")
	h.Type("zz")
	h.Press("esc")
	if tg.CapturingInput() {
		t.Error("esc must close the box")
	}
	if last := h.tagReqs(); last[len(last)-1].Opt.Name != "" {
		t.Errorf("a canceled search was sent: %+v", last[len(last)-1])
	}
}

func TestEdgeSortKeyInSearchBoxIsText(t *testing.T) {
	h := newHarness(t, true)
	tg := h.tagsScreen()
	n := len(h.tagReqs())
	h.Press("/")
	h.Type("sYy")
	if len(h.tagReqs()) != n || len(h.clip.Got) != 0 || tg.list.Ask.Filter != "" {
		t.Errorf("keys leaked out of the search box: %+v %q", tg.list.Ask, h.clip.Got)
	}
}

func TestEdgeLateTagsOfAnotherRepo(t *testing.T) {
	h := newHarness(t, true).open()
	repos := h.v.list.Pager.Items
	a := newTags(h.v.deps, repos[0], h.v.now)
	b := newTags(h.v.deps, repos[2], h.v.now)
	// A asked, its answer is held; the user left, B is open.
	h.View = a
	late := h.Step(a.Init()())
	_ = late
	pa := a.list.Pager.Items
	h.View = b
	h.Step(b.Init()())
	// An answer made for repository A reaches B.
	am := a.list.Ask
	msg := newTagsMsg(am, tag("from-a", digestA, "image", 1, "", 0))
	h.Step(msg)
	for _, it := range b.list.Pager.Items {
		if it.Name == "from-a" {
			t.Error("a late answer of another repository was applied")
		}
	}
	if len(pa) == 0 {
		t.Error("setup: A had no rows")
	}
}

func TestEdgeLateReposOfOtherScope(t *testing.T) {
	h := newHarness(t, true).open()
	late := h.Hold("S") // group ask held
	back := h.Hold("S") // back to project, held
	h.Deliver(back...)
	h.Deliver(late...)
	if h.v.list.Ask.Scope.Group {
		t.Fatal("scope")
	}
	for _, r := range h.v.list.Pager.Items {
		if strings.HasSuffix(r.Name, "") && r.ID == "gid://gitlab/ContainerRepository/6" {
			t.Error("group row in the project list")
		}
	}
}

func TestEdgeScopeGroupNotFound(t *testing.T) {
	h := newHarness(t, true).open()
	h.Press("j", "j")
	sel := h.v.list.Cur.Sel
	h.answerRepos = func(s model.Scope, _, _ string) (model.Page[model.ImageRepository], error) {
		if s.Group {
			return model.Page[model.ImageRepository]{}, gitlab.ErrNotFound
		}
		return projectRepos(), nil
	}
	h.Press("S")
	if h.LastToast() != "project is not in a group" {
		t.Errorf("toast %q", h.LastToast())
	}
	if h.v.list.Ask.Scope.Group {
		t.Error("scope stays group after notFound")
	}
	if len(h.v.list.Pager.Items) != 5 || h.v.list.Cur.Sel != sel {
		t.Errorf("rows %d sel %d (want 5, %d)", len(h.v.list.Pager.Items), h.v.list.Cur.Sel, sel)
	}
	if out := h.Screen(118, 19); strings.Contains(out, "group shop") {
		t.Errorf("filter line still says group:\n%s", out)
	}
	// a second S must try again, not stick.
	h.Press("S")
	if !h.v.list.Ask.Scope.Group && h.LastToast() != "project is not in a group" {
		t.Errorf("second S: %+v", h.v.list.Ask)
	}
}

func TestEdgeScopeGroupError(t *testing.T) {
	h := newHarness(t, true).open()
	h.answerRepos = func(s model.Scope, _, _ string) (model.Page[model.ImageRepository], error) {
		if s.Group {
			return model.Page[model.ImageRepository]{}, &gitlab.HTTPError{StatusCode: 403}
		}
		return projectRepos(), nil
	}
	h.Press("S")
	out := h.Screen(118, 19)
	if !strings.Contains(out, "⚠ insufficient permissions") {
		t.Errorf("group 403:\n%s", out)
	}
	if h.v.Summary(60) != "" {
		t.Errorf("summary after failure %q", h.v.Summary(60))
	}
	// the way back works from the error state.
	h.answerRepos = nil
	h.Press("S")
	if h.v.list.Ask.Scope.Group || len(h.v.list.Pager.Items) != 5 {
		t.Errorf("no way back: %+v rows %d", h.v.list.Ask, len(h.v.list.Pager.Items))
	}
	h.answerRepos = func(model.Scope, string, string) (model.Page[model.ImageRepository], error) {
		return model.Page[model.ImageRepository]{}, errors.New("boom")
	}
	h.Press("r")
	out = h.Screen(118, 19)
	if !strings.Contains(out, "⚠") || !strings.Contains(h.v.Summary(60), "stale") {
		t.Errorf("reload error keeps rows and says stale:\n%s\n%q", out, h.v.Summary(60))
	}
}

func TestEdgeReloadKeepsSelection(t *testing.T) {
	h := newHarness(t, true).open()
	h.Press("j", "j", "j")
	want, _ := h.v.list.Selected()
	h.Press("r")
	got, _ := h.v.list.Selected()
	if got.ID != want.ID {
		t.Errorf("repos: selection moved %s -> %s", want.ID, got.ID)
	}
	tg := h.tagsScreen()
	h.Press("j", "j")
	wt, _ := tg.list.Selected()
	h.Press("r")
	gt, _ := tg.list.Selected()
	if gt.Name != wt.Name {
		t.Errorf("tags: selection moved %s -> %s", wt.Name, gt.Name)
	}
}

func TestEdgeEscFromTagsKeepsRepoCursor(t *testing.T) {
	h := newHarness(t, true).open()
	h.Press("j", "j")
	want := h.v.list.Cur.Sel
	r, _ := h.v.list.Selected()
	tg := newTags(h.v.deps, r, h.v.now)
	h.View = tg
	h.Open()
	// esc in tags without a query asks for nothing: the shell pops the view.
	n := len(h.tagReqs())
	h.Press("esc")
	if len(h.tagReqs()) != n {
		t.Error("esc in tags with no query started a request")
	}
	if h.v.list.Cur.Sel != want {
		t.Errorf("repo cursor %d, want %d", h.v.list.Cur.Sel, want)
	}
	// the enter key pushes a view for the selected repository.
	h2 := newHarness(t, true).open()
	h2.Press("j", "j")
	msgs := h2.Step(uitest.Key("enter"))
	if len(msgs) != 1 {
		t.Fatalf("enter: %v", msgs)
	}
	push, ok := msgs[0].(ui.PushMsg)
	if !ok {
		t.Fatalf("enter produced %T", msgs[0])
	}
	if push.View.Title() != "go-ci" {
		t.Errorf("pushed %q", push.View.Title())
	}
}

func TestEdgeEnterOnEmptyList(t *testing.T) {
	h := newHarness(t, true)
	h.answerRepos = func(model.Scope, string, string) (model.Page[model.ImageRepository], error) {
		return model.Page[model.ImageRepository]{}, nil
	}
	h.open()
	if msgs := h.Step(uitest.Key("enter")); len(msgs) != 0 {
		t.Errorf("enter on nothing: %v", msgs)
	}
	tg := h.tagsScreen()
	_ = tg
	h.Press("y", "Y")
	if len(h.clip.Got) != 0 {
		t.Error("copied with no row")
	}
}

func longName(n int) string { return strings.Repeat("a-very-long-segment/", n) + "end" }

func TestEdgeLongNames(t *testing.T) {
	long := longName(12)
	tagLong := strings.Repeat("v1.2.3-rc.", 20)
	h := newHarness(t, true)
	h.answerRepos = func(model.Scope, string, string) (model.Page[model.ImageRepository], error) {
		r := repo(1, long, "registry.gitlab.com/"+long, 1, strings.Repeat("c", 80), 0)
		r.ProjectPath = long
		return model.Page[model.ImageRepository]{Items: []model.ImageRepository{r}}, nil
	}
	h.answerTags = func(string, gitlab.ListTagsOptions) (model.Page[model.ImageTag], error) {
		return model.Page[model.ImageTag]{Items: []model.ImageTag{
			tag(tagLong, digestA, strings.Repeat("k", 40), 1<<40, strings.Repeat("r", 60), 0),
		}}, nil
	}
	h.open()
	uitest.CheckScreen(t, h.v.View)
	h.Press("S")
	uitest.CheckScreen(t, h.v.View)
	h.v.list.Search.Start()
	h.v.list.Search.Set(strings.Repeat("q", 300))
	uitest.CheckScreen(t, h.v.View)
	h.v.list.Search.Clear()
	h.v.list.Ask.Query = strings.Repeat("q", 300)
	uitest.CheckScreen(t, h.v.View)
	tg := h.tagsScreen()
	for _, w := range []int{40, 80, 118, 200} {
		uitest.AssertFits(t, tg.View(w, 19), w, 19)
		uitest.AssertFits(t, h.v.View(w, 19), w, 19)
	}
	uitest.CheckScreen(t, tg.View)
	tg.list.Ask.Query = strings.Repeat("q", 300)
	uitest.CheckScreen(t, tg.View)
	tg.list.Ask.Query = ""
	tg.list.Search.Start()
	tg.list.Search.Set(strings.Repeat("q", 300))
	uitest.CheckScreen(t, tg.View)
}

func TestEdgeUnicodeWide(t *testing.T) {
	h := newHarness(t, true)
	cjk := "画像リポジトリ世界🙂🙂"
	h.answerRepos = func(model.Scope, string, string) (model.Page[model.ImageRepository], error) {
		return model.Page[model.ImageRepository]{Items: []model.ImageRepository{repo(1, cjk, "registry.gitlab.com/x/"+cjk, 2, cjk, 0)}}, nil
	}
	h.answerTags = func(string, gitlab.ListTagsOptions) (model.Page[model.ImageTag], error) {
		return model.Page[model.ImageTag]{Items: []model.ImageTag{tag(cjk, digestA, cjk, 2, cjk, 0)}}, nil
	}
	h.open()
	uitest.CheckScreen(t, h.v.View)
	tg := h.tagsScreen()
	uitest.CheckScreen(t, tg.View)
	h.Press("y")
	if len(h.clip.Got) != 0 {
		t.Errorf("non-ASCII tag copied: %q", h.clip.Got)
	}
}

func TestEdgeMissingDigestRows(t *testing.T) {
	h := newHarness(t, true)
	h.answerTags = func(string, gitlab.ListTagsOptions) (model.Page[model.ImageTag], error) {
		return model.Page[model.ImageTag]{Items: []model.ImageTag{
			tag("a", "", "image", 1, "", 0), tag("b", "", "image", 1, "", 0), tag("c", digestA, "image", 1, "", 0), tag("d", digestA, "image", 1, "", 0),
		}}, nil
	}
	tg := h.tagsScreen()
	out := h.Screen(118, 25)
	if strings.Contains(out, " = ") {
		t.Errorf("rows without a digest are marked equal to the selected one:\n%s", out)
	}
	h.Press("j")
	if strings.Contains(h.Screen(118, 25), " = ") {
		t.Error("a missing digest matched another missing digest")
	}
	h.Press("j")
	out = h.Screen(118, 25)
	if !strings.Contains(lineWith(out, "d "), "=") {
		t.Errorf("d should be marked:\n%s", out)
	}
	uitest.CheckScreen(t, tg.View)
}

func TestEdgeHostileDigestAndKind(t *testing.T) {
	h := newHarness(t, true)
	for _, d := range []string{"sha256:" + strings.Repeat("é", 20), "x", "sha256:"} {
		h.answerTags = func(string, gitlab.ListTagsOptions) (model.Page[model.ImageTag], error) {
			return model.Page[model.ImageTag]{Items: []model.ImageTag{tag("t", d, "image", 1, "", 0), tag("u", d, "image", 1, "", 0)}}, nil
		}
		tg := h.tagsScreen()
		out := tg.View(118, 19)
		if strings.ContainsAny(out, "\x07\u202e\x00") || strings.Contains(out, "\x1b]") {
			t.Errorf("digest %q leaks control text", d)
		}
		uitest.CheckScreen(t, tg.View)
		h.Press("Y")
		for _, c := range h.clip.Got {
			if strings.ContainsAny(c, "\x1b\x00\n\u202e") {
				t.Errorf("copied %q", c)
			}
		}
	}
}

func TestEdgeHostileRepoFields(t *testing.T) {
	evil := "a\x1b[31m\x1b]0;t\x07\u202e\x00\r\n"
	h := newHarness(t, true)
	h.answerRepos = func(model.Scope, string, string) (model.Page[model.ImageRepository], error) {
		r := repo(1, evil, evil, 1, evil, 0)
		r.ProjectPath = evil
		r.ID = evil
		return model.Page[model.ImageRepository]{Items: []model.ImageRepository{r}}, nil
	}
	h.open()
	for _, scope := range []bool{false, true} {
		if scope {
			h.Press("S")
		}
		raw := h.v.View(118, 19)
		for _, bad := range []string{"\x1b]", "\x07", "\u202e", "\x00", "\r"} {
			if strings.Contains(raw, bad) {
				t.Errorf("raw %q on screen (group=%v)", bad, scope)
			}
		}
		uitest.CheckScreen(t, h.v.View)
	}
	h.v.list.Ask.Query = evil
	if raw := h.v.View(118, 19); strings.Contains(raw, "\x1b]") || strings.Contains(raw, "\x07") {
		t.Error("query is not sanitised")
	}
	tg := h.tagsScreen()
	if raw := tg.Title(); strings.ContainsAny(raw, "\x1b\x07\x00\u202e\r\n") {
		t.Errorf("title %q", raw)
	}
	uitest.CheckScreen(t, tg.View)
	h.Press("y", "Y")
	if len(h.clip.Got) != 0 {
		t.Errorf("hostile location copied: %q", h.clip.Got)
	}
}

func unsafeLocation(l string) bool {
	return l == "" || strings.ContainsAny(l, " $;\n[") || strings.HasPrefix(l, "-")
}

func TestEdgeCopyAddressCannotBeBuilt(t *testing.T) {
	for _, location := range []string{"", "no-slash", "reg host/x", "-evil/x", "[::1]:5000/x", "reg.example/$(id)", "reg.example/;rm", "reg.example/x\n"} {
		h := newHarness(t, true)
		h.answerRepos = func(model.Scope, string, string) (model.Page[model.ImageRepository], error) {
			return model.Page[model.ImageRepository]{Items: []model.ImageRepository{repo(1, "x", location, 1, "", 0)}}, nil
		}
		h.tagsScreen()
		h.Press("y", "Y")
		if toast := h.LastToast(); unsafeLocation(location) && (len(h.clip.Got) != 0 || toast != "unsafe name: copy disabled" && toast != "address outside this project: copy disabled") {
			t.Errorf("location %q: copied %q toast %q", location, h.clip.Got, h.LastToast())
		}
		uitest.CheckScreen(t, h.View.View)
	}
}

func TestEdgeRepoWithoutLocationPrefix(t *testing.T) {
	h := newHarness(t, true)
	h.answerRepos = func(model.Scope, string, string) (model.Page[model.ImageRepository], error) {
		return model.Page[model.ImageRepository]{Items: []model.ImageRepository{repo(1, "x", "", 1, "", 0), repo(2, "y", "nohost", 1, "", 0)}}, nil
	}
	h.open()
	out := h.Screen(118, 19)
	if strings.Contains(out, "<nil>") || strings.Contains(out, "%!") {
		t.Errorf("odd text:\n%s", out)
	}
	h.Press("j")
	uitest.CheckScreen(t, h.v.View)
}

func TestEdgeHintsEveryMode(t *testing.T) {
	h := newHarness(t, true).open()
	tg := newTags(h.v.deps, model.ImageRepository{}, h.v.now)
	check := func(name string, hints []ui.Hint) {
		for _, w := range []int{40, 60, 80} {
			var pairs [][2]string
			for _, hint := range ui.FitHints(hints, w) {
				pairs = append(pairs, [2]string{hint.Key, hint.Label})
			}
			if got := 1 + uitest.HintsWidth(pairs); got > w {
				t.Errorf("%s at %d: %d columns", name, w, got)
			}
		}
	}
	check("repos", h.v.Hints())
	check("tags", tg.Hints())
	h.v.list.Search.Start()
	check("repos search", h.v.Hints())
	tg.list.Search.Start()
	check("tags search", tg.Hints())
}

func TestEdgeTagsTitleWithoutName(t *testing.T) {
	h := newHarness(t, true).open()
	r := model.ImageRepository{ProjectPath: "shop/shop-api", Location: loc}
	tg := newTags(h.v.deps, r, h.v.now)
	if tg.Title() != "shop-api" {
		t.Errorf("title %q", tg.Title())
	}
	r.ProjectPath = ""
	if got := newTags(h.v.deps, r, h.v.now).Title(); strings.ContainsAny(got, "\x00") {
		t.Errorf("title %q", got)
	}
	uitest.CheckScreen(t, tg.View)
}

func TestEdgeNoSubscriptions(t *testing.T) {
	h := newHarness(t, true).open()
	if h.v.Subscriptions() != nil || newTags(h.v.deps, model.ImageRepository{}, h.v.now).Subscriptions() != nil {
		t.Error("subscriptions must be nil")
	}
}

func TestEdgeTagsErrorStates(t *testing.T) {
	for name, err := range map[string]error{
		"403": &gitlab.HTTPError{StatusCode: 403}, "404": gitlab.ErrNotFound, "429": &gitlab.HTTPError{StatusCode: 429}, "plain": errors.New("boom"),
	} {
		h := newHarness(t, true)
		h.answerTags = func(string, gitlab.ListTagsOptions) (model.Page[model.ImageTag], error) {
			return model.Page[model.ImageTag]{}, err
		}
		tg := h.tagsScreen()
		out := h.Screen(80, 6)
		if !strings.Contains(out, "⚠") {
			t.Errorf("%s: no warning:\n%s", name, out)
		}
		if name == "403" && !strings.Contains(out, "insufficient permissions") {
			t.Errorf("403 text:\n%s", out)
		}
		h.Press("y", "Y", "j", "G")
		uitest.CheckScreen(t, tg.View)
	}
}

func TestEdgeTagsPageErrorKeepsRows(t *testing.T) {
	h := newHarness(t, true)
	calls := 0
	h.answerTags = func(_ string, o gitlab.ListTagsOptions) (model.Page[model.ImageTag], error) {
		calls++
		if o.After != "" {
			return model.Page[model.ImageTag]{}, errors.New("page 2 failed")
		}
		return pagedTags(45)("", o)
	}
	tg := h.tagsScreen()
	h.Press("G")
	if len(tg.list.Pager.Items) != 20 {
		t.Fatalf("rows %d", len(tg.list.Pager.Items))
	}
	out := h.Screen(118, 25)
	if !strings.Contains(out, "⚠ page 2 failed") || !strings.Contains(tg.Summary(80), "stale") {
		t.Errorf("page error:\n%s\n%q", out, tg.Summary(80))
	}
	h.Press("G")
	if calls != 2 {
		t.Errorf("a failed page must not be retried by moving: %d calls", calls)
	}
	h.Press("r")
	if calls != 3 {
		t.Errorf("r retries: %d", calls)
	}
}

func newTagsMsg(ask listview.Ask, items ...model.ImageTag) listview.PageMsg[model.ImageTag] {
	return listview.PageMsg[model.ImageTag]{Ask: ask, Seq: 1, Page: model.Page[model.ImageTag]{Items: items}}
}

// bug: shortDigest slices the sanitised text with the length of the raw one.
func TestEdgeShortDigestHostile(t *testing.T) {
	for _, d := range []string{"sha256:\x00\x00\x00", "\x1b[31m", "sha256:\x1b]0;x\x07", "sha256:\u202e\u202e", "sha256:a\u200bb"} {
		if got := shortDigest(d); len(got) > digestShown {
			t.Errorf("%q -> %q", d, got)
		}
	}
}

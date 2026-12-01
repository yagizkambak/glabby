package registry

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/telemetry"

	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/gitlab"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

func TestReposGolden(t *testing.T) {
	for _, group := range []bool{false, true} {
		name := map[bool]string{false: "repos", true: "repos_group"}[group]
		uitest.ForWidths(t, []int{80, 118}, func(t *testing.T, w int) {
			h := newHarness(t, true).open()
			if group {
				h.Press("S")
			}
			uitest.Golden(t, fmt.Sprintf("testdata/%s_%d.golden", name, w), h.Screen(w, 19))
		})
	}
}

func TestTagsGolden(t *testing.T) {
	uitest.ForWidths(t, []int{80, 118}, func(t *testing.T, w int) {
		h := newHarness(t, true)
		h.tagsScreen()
		uitest.Golden(t, fmt.Sprintf("testdata/tags_%d.golden", w), h.Screen(w, 19))
	})
}

func TestScreensFit(t *testing.T) {
	h := newHarness(t, true).open()
	uitest.CheckScreen(t, h.v.View)
	h.Press("S")
	uitest.CheckScreen(t, h.v.View)
	h.v.list.Search.Start()
	uitest.CheckScreen(t, h.v.View)
	tg := newHarness(t, true).tagsScreen()
	uitest.CheckScreen(t, tg.View)
	tg.list.Search.Start()
	uitest.CheckScreen(t, tg.View)
}

func TestRegistryHostOverride(t *testing.T) {
	h := newHarnessCtx(t, true, config.Context{Name: "work", Host: "gitlab.com", RegistryHost: "reg.corp.example:5050/mirror"}).open()
	out := h.Screen(118, 19)
	if !strings.Contains(out, "reg.corp.example:5050/mirror/shop/shop-api") || strings.Contains(out, "registry.gitlab.com") {
		t.Errorf("override not applied:\n%s", out)
	}
	if !strings.Contains(lineWith(out, "scope"), "reg.corp.example:5050/mirror/shop/shop-api") {
		t.Errorf("prefix: %q", lineWith(out, "scope"))
	}
	tg := h.tagsScreen()
	h.Press("y")
	if got := h.clip.Got; len(got) != 1 || got[0] != "docker pull reg.corp.example:5050/mirror/shop/shop-api:latest" {
		t.Errorf("copied %q", got)
	}
	if strings.Contains(tg.View(118, 19), "registry.gitlab.com") {
		t.Error("tags screen shows the original host")
	}
}

func TestOnPremLocation(t *testing.T) {
	h := newHarnessCtx(t, true, config.Context{Name: "onprem", Host: "git.corp.example"})
	h.answerRepos = func(model.Scope, string, string) (model.Page[model.ImageRepository], error) {
		return model.Page[model.ImageRepository]{Items: []model.ImageRepository{
			repo(1, "app", "git.corp.example:5050/shop/shop-api", 3, "", 0),
		}}, nil
	}
	h.open()
	out := h.Screen(118, 19)
	if !strings.Contains(out, "git.corp.example:5050/shop/shop-api") || strings.Contains(out, "gitlab.com") {
		t.Errorf("on-prem screen:\n%s", out)
	}
	h.tagsScreen()
	h.Press("y", "Y")
	for _, c := range h.clip.Got {
		if !strings.Contains(c, "git.corp.example:5050/shop/shop-api:") && !strings.Contains(c, "git.corp.example:5050/shop/shop-api@") || strings.Contains(c, "gitlab.com") {
			t.Errorf("copied %q", c)
		}
	}
	if len(h.clip.Got) != 2 {
		t.Errorf("copied %v", h.clip.Got)
	}
}

func TestSameDigestMark(t *testing.T) {
	h := newHarness(t, true)
	h.tagsScreen()
	out := h.Screen(118, 19)
	if sel := lineWith(out, "▌"); strings.Contains(sel, "=") || !strings.Contains(sel, "latest") {
		t.Errorf("selected row must not be marked: %q", sel)
	}
	if !strings.Contains(lineWith(out, "2.14.0"), "=") {
		t.Errorf("same digest not marked:\n%s", out)
	}
	for _, n := range []string{"main-7c1e90ab", "cache"} {
		if strings.Contains(lineWith(out, n), " = ") {
			t.Errorf("%s marked", n)
		}
	}
	h.Press("G") // cache has no digest: nothing is marked
	if strings.Contains(strings.Join(lines(h.Screen(118, 19))[3:9], "\n"), " = ") {
		t.Error("an empty digest marks rows")
	}
}

func TestCopyByTagAndDigest(t *testing.T) {
	h := newHarness(t, true)
	h.tagsScreen()
	h.Press("y")
	if h.LastToast() != "copied docker pull" || h.LastAction() != telemetry.ActionCopyText {
		t.Errorf("toast %q", h.LastToast())
	}
	h.Press("Y")
	if h.LastToast() != "copied docker pull by digest" {
		t.Errorf("toast %q", h.LastToast())
	}
	want := []string{"docker pull " + "registry.gitlab.com/shop/shop-api:latest", "docker pull registry.gitlab.com/shop/shop-api@" + digestA}
	if strings.Join(h.clip.Got, "|") != strings.Join(want, "|") {
		t.Errorf("copied %q", h.clip.Got)
	}
}

func TestNoDigest(t *testing.T) {
	h := newHarness(t, true)
	h.tagsScreen()
	h.Press("G", "Y")
	if h.LastToast() != "no digest" || len(h.clip.Got) != 0 {
		t.Errorf("toast %q copied %q", h.LastToast(), h.clip.Got)
	}
	if !strings.Contains(lineWith(h.Screen(118, 19), "by digest"), "no digest") {
		t.Error("box does not say no digest")
	}
	h.Press("y")
	if h.LastToast() != "copied docker pull" {
		t.Errorf("by tag still works: %q", h.LastToast())
	}
}

func TestUnsafeTag(t *testing.T) {
	h := newHarness(t, true)
	h.answerTags = func(string, gitlab.ListTagsOptions) (model.Page[model.ImageTag], error) {
		return model.Page[model.ImageTag]{Items: []model.ImageTag{tag("v1$(id)", digestA, "image", 1, "", 0)}}, nil
	}
	h.tagsScreen()
	h.Press("y", "Y")
	if h.LastToast() != "unsafe name: copy disabled" || len(h.clip.Got) != 0 {
		t.Errorf("toast %q copied %q", h.LastToast(), h.clip.Got)
	}
	if !strings.Contains(h.Screen(118, 19), "⚠ unsafe name: copy disabled") {
		t.Error("box does not warn")
	}
}

func TestSortAndSearch(t *testing.T) {
	h := newHarness(t, true)
	h.tagsScreen()
	h.Press("s")
	h.Press("/")
	h.Type("2.1")
	h.Press("enter")
	reqs := h.tagReqs()
	if len(reqs) != 3 {
		t.Fatalf("requests %+v", reqs)
	}
	if reqs[1].Opt.ByName != true || reqs[2].Opt.Name != "2.1" || !reqs[2].Opt.ByName {
		t.Errorf("options %+v", reqs)
	}
	out := h.Screen(118, 19)
	if !strings.Contains(out, "sort name") || !strings.Contains(out, "name 2.1") {
		t.Errorf("chips:\n%s", out)
	}
	h.Press("s")
	if got := h.tagReqs()[3].Opt; got.ByName || got.Name != "2.1" {
		t.Errorf("back to newest keeps the search: %+v", got)
	}
}

func TestTagsLateResult(t *testing.T) {
	h := newHarness(t, true)
	tg := h.tagsScreen()
	byName := h.Hold("s") // sort by name, answer held
	newest := h.Hold("s") // and back: a newer ask
	h.Deliver(byName...)
	if n := len(tg.list.Pager.Items); n != 0 {
		t.Errorf("a late answer of the old order was shown (%d rows)", n)
	}
	h.Deliver(newest...)
	if n := len(tg.list.Pager.Items); n != 4 || tg.list.Ask.Filter != "" {
		t.Errorf("current answer missing: %d rows, ask %+v", n, tg.list.Ask)
	}
}

func TestRegistryDisabled(t *testing.T) {
	h := newHarness(t, true)
	h.answerRepos = func(model.Scope, string, string) (model.Page[model.ImageRepository], error) {
		return model.Page[model.ImageRepository]{}, gitlab.ErrRegistryDisabled
	}
	h.open()
	if out := h.Screen(72, 5); !strings.Contains(out, "⚠ container registry is disabled for this project") {
		t.Errorf("screen:\n%s", out)
	}
	if h.v.Summary(60) != "" {
		t.Error("no summary after a first failure")
	}
}

func TestForbidden(t *testing.T) {
	// GitLab answers no access with 200 and null, which the client reports as
	// ErrNoAccess; an HTTP 403 reads the same.
	for _, err := range []error{gitlab.ErrNoAccess, &gitlab.HTTPError{StatusCode: 403}} {
		h := newHarness(t, true)
		h.answerRepos = func(model.Scope, string, string) (model.Page[model.ImageRepository], error) {
			return model.Page[model.ImageRepository]{}, err
		}
		h.open()
		if out := h.Screen(72, 5); !strings.Contains(out, "⚠ insufficient permissions") {
			t.Errorf("%v: screen:\n%s", err, out)
		}
		h = newHarness(t, true)
		h.answerTags = func(string, gitlab.ListTagsOptions) (model.Page[model.ImageTag], error) {
			return model.Page[model.ImageTag]{}, err
		}
		tg := h.tagsScreen()
		if out := uitest.Strip(tg.View(72, 5)); !strings.Contains(out, "⚠ insufficient permissions") || strings.Contains(out, "gid:") {
			t.Errorf("%v: tags screen:\n%s", err, out)
		}
	}
}

func TestCountUnderSearch(t *testing.T) {
	h := newHarness(t, true)
	h.answerTags = func(string, gitlab.ListTagsOptions) (model.Page[model.ImageTag], error) {
		return model.Page[model.ImageTag]{Items: tagPage().Items[:2]}, nil
	}
	tg := h.tagsScreen()
	h.Press("/")
	h.Type("2.1")
	h.Press("enter")
	out := h.Screen(118, 19)
	if strings.Contains(out, "148") || !strings.Contains(out, " 2 tags") || strings.Contains(tg.Summary(80), "148") {
		t.Errorf("tag count under search:\n%s\n%s", out, tg.Summary(80))
	}
	r := newHarness(t, true)
	r.open()
	r.Press("/")
	r.Type("sh")
	r.Press("enter")
	if out := r.Screen(118, 19); strings.Contains(out, "of 5") || strings.Contains(r.v.Summary(80), "5 ") && !strings.Contains(r.v.Summary(80), "5 repositories") {
		t.Errorf("repository count under search:\n%s", out)
	}
}

func TestSingular(t *testing.T) {
	h := newHarness(t, true)
	h.answerRepos = func(model.Scope, string, string) (model.Page[model.ImageRepository], error) {
		return model.Page[model.ImageRepository]{Total: 1, Items: projectRepos().Items[:1]}, nil
	}
	h.open()
	if out := h.Screen(118, 19) + h.v.Summary(80); !strings.Contains(out, "1 of 1 repository") || !strings.Contains(out, "1 repository") || strings.Contains(out, "1 repositories") {
		t.Errorf("singular:\n%s", out)
	}
}

func TestPrefixIsLowerCase(t *testing.T) {
	h := newHarness(t, true)
	h.v.deps.Project = "Shop/Shop-API"
	h.v.list.Ask.Scope = model.Scope{Path: "Shop/Shop-API"}
	h.open()
	if first := lines(h.Screen(118, 19))[0]; !strings.Contains(first, "registry.gitlab.com/shop/shop-api") {
		t.Errorf("prefix is not what is copied: %q", first)
	}
}

func TestOutsideProjectNotCopied(t *testing.T) {
	for _, location := range []string{
		"registry.gitlab.com/other/project", "registry.gitlab.com/shop/shop-api-evil",
		"registry.gitlab.com/shop", "registry.gitlab.com/shop/shop-api/../x", "nohost",
	} {
		h := newHarness(t, true)
		h.answerRepos = func(model.Scope, string, string) (model.Page[model.ImageRepository], error) {
			return model.Page[model.ImageRepository]{Items: []model.ImageRepository{repo(1, "x", location, 3, "", 0)}}, nil
		}
		tg := h.tagsScreen()
		h.Press("y", "Y")
		if toast := h.LastToast(); len(h.clip.Got) != 0 || toast != "address outside this project: copy disabled" && !strings.Contains(location, "..") {
			t.Errorf("%s: copied %q toast %q", location, h.clip.Got, h.LastToast())
		}
		if !strings.Contains(uitest.Strip(tg.View(118, 19)), "⚠ ") {
			t.Errorf("%s: box does not warn", location)
		}
	}
}

func TestOutsideProjectGroupScope(t *testing.T) {
	h := newHarness(t, true)
	h.answerRepos = func(model.Scope, string, string) (model.Page[model.ImageRepository], error) {
		bad := repo(7, "evil", "registry.gitlab.com/other/x", 1, "", 0)
		bad.ProjectPath = "other/x"
		fake := repo(8, "fake", "registry.gitlab.com/shop/sub/app", 1, "", 0)
		fake.ProjectPath = "shop/sub/app"
		return model.Page[model.ImageRepository]{Items: []model.ImageRepository{fake, bad}}, nil
	}
	h.open()
	h.Press("S")
	tg := newTags(h.v.deps, h.v.list.Pager.Items[0], h.v.now)
	tg.scope = h.v.list.Ask.Scope
	if _, _, err := tg.pulls(model.ImageTag{Name: "v1"}); err != nil {
		t.Errorf("a project inside the group: %v", err)
	}
	tg = newTags(h.v.deps, h.v.list.Pager.Items[1], h.v.now)
	tg.scope = h.v.list.Ask.Scope
	if _, _, err := tg.pulls(model.ImageTag{Name: "v1"}); err == nil {
		t.Error("a project outside the group was allowed")
	}
}

func TestNonDefaultTheme(t *testing.T) {
	t.Cleanup(func() { _ = theme.Apply("") })
	h := newHarness(t, true).open()
	tg := newHarness(t, true).tagsScreen()
	before, tagsBefore := h.Screen(118, 19), uitest.Strip(tg.View(118, 19))
	if err := theme.Apply(theme.Names()[len(theme.Names())-1]); err != nil {
		t.Fatal(err)
	}
	if after := h.Screen(118, 19); after != before {
		t.Errorf("a theme changes colours only:\n%s\n%s", before, after)
	}
	if after := uitest.Strip(tg.View(118, 19)); after != tagsBefore {
		t.Errorf("tags: a theme changes colours only")
	}
	uitest.CheckScreen(t, h.v.View)
	uitest.CheckScreen(t, tg.View)
}

func TestHostileTags(t *testing.T) {
	evil := "a\x1b[31mred\x1b]0;title\x07\u202eevil\x00"
	h := newHarness(t, true)
	h.answerTags = func(string, gitlab.ListTagsOptions) (model.Page[model.ImageTag], error) {
		return model.Page[model.ImageTag]{Items: []model.ImageTag{tag(evil, digestA, evil, 1, evil, 0)}}, nil
	}
	h.answerRepos = func(model.Scope, string, string) (model.Page[model.ImageRepository], error) {
		r := repo(1, evil, evil+"/x", 1, evil, 0)
		return model.Page[model.ImageRepository]{Items: []model.ImageRepository{r}}, nil
	}
	h.open()
	check := func(v ui.View) {
		raw := v.View(118, 19)
		for _, bad := range []string{"\x1b]", "\x07", "\u202e", "\x00", "title\x07"} {
			if strings.Contains(raw, bad) {
				t.Errorf("raw %q on screen", bad)
			}
		}
	}
	check(h.v)
	tg := h.tagsScreen()
	check(tg)
	h.Press("y")
	if len(h.clip.Got) != 0 {
		t.Errorf("a hostile tag was copied: %q", h.clip.Got)
	}
}

func TestHintsFit80(t *testing.T) {
	h := newHarness(t, true).open()
	for _, hints := range [][]ui.Hint{h.v.Hints(), newTags(h.v.deps, model.ImageRepository{}, h.v.now).Hints()} {
		var pairs [][2]string
		for _, hint := range ui.FitHints(hints, 80) {
			pairs = append(pairs, [2]string{hint.Key, hint.Label})
		}
		if w := 1 + uitest.HintsWidth(pairs); w > 80 {
			t.Errorf("hints take %d columns: %v", w, pairs)
		}
	}
}

func TestRequestCount(t *testing.T) {
	h := newHarness(t, true).open()
	if n := len(h.repoReqs()); n != 1 {
		t.Fatalf("open: %d requests", n)
	}
	h.Press("j", "k", "G", "g")
	if n := len(h.repoReqs()); n != 1 {
		t.Errorf("moving: %d requests", n)
	}
	h.Press("r")
	if n := len(h.repoReqs()); n != 2 {
		t.Errorf("reload: %d requests", n)
	}
	h.tagsScreen()
	if n := len(h.tagReqs()); n != 1 {
		t.Fatalf("tags open: %d", n)
	}
	h.Press("j", "j", "k")
	if n := len(h.tagReqs()); n != 1 {
		t.Errorf("tags moving: %d", n)
	}
	h.Press("G") // last loaded row with a next page: one more request
	if n := len(h.tagReqs()); n != 2 {
		t.Errorf("next page: %d", n)
	}
	if got := h.tagReqs()[1].Opt.After; got != "c2" {
		t.Errorf("cursor %q", got)
	}
}

func TestReadOnly(t *testing.T) {
	h := newHarness(t, false)
	h.tagsScreen()
	h.Press("y", "Y")
	if h.LastToast() != "copied docker pull by digest" || len(h.clip.Got) != 2 {
		t.Errorf("read-only copy: %q %q", h.LastToast(), h.clip.Got)
	}
	h.Press("s")
	if strings.Contains(h.LastToast(), "read-only") {
		t.Errorf("toast %q", h.LastToast())
	}
}

func TestScopeAndNoGroup(t *testing.T) {
	h := newHarness(t, true).open()
	h.Press("S")
	if !strings.Contains(h.Screen(118, 19), "group shop") || !strings.Contains(h.Screen(118, 19), "shop-api/shop-api/worker") {
		t.Errorf("group screen:\n%s", h.Screen(118, 19))
	}
	h.answerRepos = func(s model.Scope, _, _ string) (model.Page[model.ImageRepository], error) {
		if s.Group {
			return model.Page[model.ImageRepository]{}, errors.New("x")
		}
		return projectRepos(), nil
	}
	h.Press("S")
	if got := h.repoReqs(); !got[len(got)-1].Scope.Group == false {
		t.Errorf("S in group returns to the project: %+v", got)
	}
	h.v.deps.Project = "solo"
	h.v.list.Ask.Scope = model.Scope{Path: "solo"}
	h.Press("S")
	if h.LastToast() != "project is not in a group" {
		t.Errorf("toast %q", h.LastToast())
	}
}

func TestStates(t *testing.T) {
	h := newHarness(t, true)
	if out := h.Screen(72, 4); !strings.Contains(out, "loading repositories…") {
		t.Errorf("loading:\n%s", out)
	}
	h.answerRepos = func(model.Scope, string, string) (model.Page[model.ImageRepository], error) {
		return model.Page[model.ImageRepository]{}, nil
	}
	h.open()
	if out := h.Screen(72, 4); !strings.Contains(out, "no image repositories in this project") {
		t.Errorf("empty:\n%s", out)
	}
	h.Press("/")
	h.Type("zz")
	h.Press("enter")
	if out := h.Screen(72, 4); !strings.Contains(out, `no image repositories match "zz"`) {
		t.Errorf("no match:\n%s", out)
	}
	tg := newHarness(t, true)
	tg.answerTags = func(string, gitlab.ListTagsOptions) (model.Page[model.ImageTag], error) {
		return model.Page[model.ImageTag]{}, nil
	}
	tv := tg.tagsScreen()
	if out := tv.View(72, 4); !strings.Contains(out, "no tags") {
		t.Errorf("no tags:\n%s", out)
	}
}

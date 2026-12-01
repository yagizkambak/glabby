package packages

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/gitlab"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

func TestScopeSwitch(t *testing.T) {
	h := newHarness(t, true)
	h.answer = answerByScope
	h.open()
	held := h.Hold("S")
	if out := h.Screen(118, 25); strings.Contains(out, "@shop/ui") || !strings.Contains(out, "loading packages…") || !strings.Contains(out, "group shop") {
		t.Errorf("the project's rows must not show under the group's filter:\n%s", out)
	}
	h.Deliver(held...)
	if out := h.Screen(118, 25); !strings.Contains(out, "@shop/checkout") || !strings.Contains(out, "shop-web") {
		t.Errorf("group rows missing:\n%s", out)
	}
	h.Press("S")
	reqs := h.requests()
	want := []model.Scope{{Path: testProject}, {Path: "shop", Group: true}, {Path: testProject}}
	if len(reqs) != len(want) {
		t.Fatalf("requests = %v", reqs)
	}
	for i, w := range want {
		if reqs[i].Scope != w {
			t.Errorf("request %d scope = %+v, want %+v", i, reqs[i].Scope, w)
		}
	}
	if out := h.Screen(118, 25); strings.Contains(out, "@shop/checkout") || !strings.Contains(out, "scope project") {
		t.Errorf("back in the project:\n%s", out)
	}
}

func TestPackagesScopeKeepsFilters(t *testing.T) {
	h := newHarness(t, true)
	h.answer = answerByScope
	h.open()
	h.Press("t")
	h.Press("S")
	if r := h.requests(); r[len(r)-1].Opt.Type != "npm" {
		t.Errorf("the type filter was lost on a scope switch: %+v", r[len(r)-1])
	}
}

func TestScopeLateResult(t *testing.T) {
	h := newHarness(t, true)
	h.answer = answerByScope
	h.open()
	toGroup := h.Hold("S")
	back := h.Hold("S")
	h.Deliver(back...)
	h.Deliver(toGroup...) // the group's answer arrives after the user went back
	if out := h.Screen(118, 25); strings.Contains(out, "@shop/checkout") {
		t.Errorf("late group answer shown in the project scope:\n%s", out)
	}
	if got := h.v.list.Pager.Total; got != 214 {
		t.Errorf("total = %d, the project's", got)
	}
}

func TestPackagesLateResultOfAnotherProject(t *testing.T) {
	h := newHarness(t, true)
	cmd := h.v.Init()
	msgs := uitest.Msgs(cmd)
	other := newHarness(t, true)
	other.v.deps.Project = "other/proj"
	other.Deliver(msgs...) // this answer belongs to shop/shop-api
	if other.v.list.Pager.Loaded || len(other.v.list.Pager.Items) != 0 {
		t.Errorf("an answer for another project was applied: %+v", other.v.list.Pager)
	}
	// The same through the shell: the view was replaced before the answer came.
	s := ui.NewShell(h.v.deps, []ui.Module{Module()}, "packages", nil)
	s.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	s.Update(ui.SwitchProjectMsg{Project: "new/proj"})
	s.Update(msgs[0])
	if out := s.View(); strings.Contains(out, "@shop/ui") {
		t.Errorf("old project's packages rendered in the new project:\n%s", out)
	}
}

func TestPackagesNoGroupWithoutParent(t *testing.T) {
	h := newHarness(t, true)
	h.v.deps.Project = "solo"
	h.v.list.Ask.Scope = model.Scope{Path: "solo"}
	h.open()
	h.Press("S")
	if h.LastToast() != "project is not in a group" || len(h.requests()) != 1 {
		t.Errorf("toast %q, requests %d: a project without a parent needs no request", h.LastToast(), len(h.requests()))
	}
}

func TestNoGroup(t *testing.T) {
	h := newHarness(t, true)
	h.v.deps.Project = "alice/tool"
	h.v.list.Ask.Scope = model.Scope{Path: "alice/tool"}
	h.answer = func(s model.Scope, _ gitlab.ListPackagesOptions) (model.Page[model.Package], error) {
		if s.Group {
			return model.Page[model.Package]{}, notFound()
		}
		return projectPage(), nil
	}
	h.open()
	h.selectRow(4)
	h.Press("S")
	if h.LastToast() != "project is not in a group" {
		t.Errorf("toast = %q", h.LastToast())
	}
	out := h.Screen(118, 25)
	if h.v.list.Ask.Scope.Group || h.v.list.Cur.Sel != 4 || !strings.Contains(out, "▌ generic") || !strings.Contains(out, "scope project") {
		t.Errorf("scope, rows and cursor must stay (sel %d):\n%s", h.v.list.Cur.Sel, out)
	}
	if h.v.list.Pager.Err != nil || h.v.list.Pager.Loading {
		t.Errorf("pager = %+v", h.v.list.Pager)
	}
	h.Press("S") // the notFound did not break the key
	if h.LastToast() != "project is not in a group" || len(h.requests()) != 3 {
		t.Errorf("second S: toast %q requests %d", h.LastToast(), len(h.requests()))
	}
}

func TestPackagesGroupForbidden(t *testing.T) {
	h := newHarness(t, true)
	h.answer = func(s model.Scope, _ gitlab.ListPackagesOptions) (model.Page[model.Package], error) {
		if s.Group {
			return model.Page[model.Package]{}, errors.New("insufficient permissions")
		}
		return projectPage(), nil
	}
	h.open()
	h.Press("S")
	if out := h.Screen(118, 25); !strings.Contains(out, "⚠ insufficient permissions") || !strings.Contains(out, "group shop") {
		t.Errorf("a 403 shows the normal error line:\n%s", out)
	}
	if h.LastToast() != "" {
		t.Errorf("toast = %q", h.LastToast())
	}
	h.Press("S")
	if h.v.list.Ask.Scope.Group || !strings.Contains(h.Screen(118, 25), "@shop/ui") {
		t.Error("S must go back from a group that cannot be read")
	}
}

func notFound() error { return errNotFound{} }

type errNotFound struct{}

func (errNotFound) Error() string { return "group not found" }
func (errNotFound) Unwrap() error { return gitlab.ErrNotFound }

func TestTypeCycle(t *testing.T) {
	h := newHarness(t, true)
	h.answer = func(model.Scope, gitlab.ListPackagesOptions) (model.Page[model.Package], error) {
		pg := projectPage()
		pg.Items = append(pg.Items, pkg(50, "debian", "shop-agent", "1.2.0-1", 0), pkg(51, "bad-type!", "x", "1", 0))
		return pg, nil
	}
	h.open()
	want := []string{"npm", "maven", "nuget", "pypi", "generic", "helm", "composer", "conan", "golang", "terraform_module", "debian", ""}
	for _, w := range want {
		h.Press("t")
		got := h.requests()[len(h.requests())-1].Opt.Type
		if got != w {
			t.Fatalf("t gave %q, want %q", got, w)
		}
	}
	if out := h.Screen(118, 25); !strings.Contains(out, "type all") {
		t.Errorf("filter line:\n%s", out)
	}
	h.Press("t")
	if out := h.Screen(118, 25); !strings.Contains(lines(out)[0], "type npm") {
		t.Errorf("filter line:\n%s", out)
	}
}

func TestServerSearch(t *testing.T) {
	h := newHarness(t, true).open()
	h.Press("/")
	if !h.v.CapturingInput() {
		t.Fatal("the search box must capture input")
	}
	h.Type("shop cli")
	if n := len(h.requests()); n != 1 {
		t.Fatalf("typing sent requests: %d", n)
	}
	h.Press("enter")
	reqs := h.requests()
	if len(reqs) != 2 || reqs[1].Opt.Name != "shop cli" || h.v.CapturingInput() {
		t.Fatalf("requests = %+v", reqs)
	}
	if first := lines(h.Screen(118, 25))[0]; !strings.Contains(first, "name shop cli") {
		t.Errorf("filter line: %q", first)
	}
	h.Press("enter") // nothing opened: no request for an unchanged query
	h.Press("/", "enter")
	if n := len(h.requests()); n != 2 {
		t.Errorf("applying an unchanged query sent a request: %d", n)
	}
	h.Press("/", "backspace", "backspace", "backspace", "backspace", "backspace", "backspace", "backspace", "backspace", "enter")
	if r := h.requests(); len(r) != 3 || r[2].Opt.Name != "" {
		t.Errorf("an empty query + enter must clear the search: %+v", r)
	}
	h.Press("/")
	h.Type("abc")
	h.Press("enter", "esc")
	if r := h.requests(); len(r) != 5 || r[4].Opt.Name != "" || h.v.list.Search.Query() != "" {
		t.Errorf("esc must clear an applied search first: %+v", r)
	}
	h.Press("esc")
	if n := len(h.requests()); n != 5 {
		t.Errorf("esc with nothing applied sent a request: %d", n)
	}
}

func TestReload(t *testing.T) {
	h := newHarness(t, true).open()
	held := h.Hold("r")
	if out := h.Screen(118, 25); !strings.Contains(out, "@shop/ui") {
		t.Errorf("a reload keeps the old rows until the answer arrives:\n%s", out)
	}
	h.Deliver(held...)
	if n := len(h.requests()); n != 2 || h.v.list.Pager.Loading {
		t.Errorf("requests %d loading %v", n, h.v.list.Pager.Loading)
	}
	// An answer to the first of two reloads is dropped.
	first := h.Hold("r")
	h.answer = func(model.Scope, gitlab.ListPackagesOptions) (model.Page[model.Package], error) {
		return model.Page[model.Package]{Total: 1, Items: []model.Package{pkg(77, "npm", "second", "1.0.0", 0)}}, nil
	}
	second := h.Hold("r")
	h.Deliver(second...)
	h.Deliver(first...)
	if h.v.list.Pager.Items[0].Name != "second" {
		t.Errorf("a stale reload overwrote the newer rows: %v", h.v.list.Pager.Items[0].Name)
	}
}

func TestPackagesLateResultInheritsNoContext(t *testing.T) {
	a := newHarness(t, true)
	a.v.deps.Context = config.Context{Name: "other", Host: "gitlab.com"}
	b := newHarness(t, true)
	a.Deliver(uitest.Msgs(b.v.Init())...)
	if a.v.list.Pager.Loaded {
		t.Error("an answer fetched for another context was applied")
	}
}

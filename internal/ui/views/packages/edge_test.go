package packages

import (
	"errors"
	"strings"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/gitlab"
	"gitlab.com/yagizkambak/glabby/internal/model"
)

func personalNamespace(s model.Scope, _ gitlab.ListPackagesOptions) (model.Page[model.Package], error) {
	if s.Group {
		return model.Page[model.Package]{}, notFound()
	}
	return projectPage(), nil
}

func TestQAScopeThenTypeBeforeNotFound(t *testing.T) {
	h := newHarness(t, true)
	h.answer = personalNamespace
	h.open()
	s := h.Hold("S")
	h.Press("t") // type npm; its group answer is notFound too
	h.Deliver(s...)
	if h.v.list.Ask.Scope.Group {
		t.Fatalf("scope must be restored")
	}
	reqs := h.requests()
	last := reqs[len(reqs)-1]
	// rows on screen were loaded with type "" so the chip must say all, or rows must be reloaded.
	out := h.Screen(118, 25)
	if h.v.list.Ask.Filter != "" && len(reqs) == 3 {
		t.Errorf("chip says type %q but rows are of the unfiltered list (last req %+v):\n%s", h.v.list.Ask.Filter, last, out)
	}
}

func TestQAScopeThenSearchBeforeNotFound(t *testing.T) {
	h := newHarness(t, true)
	h.answer = personalNamespace
	h.open()
	s := h.Hold("S") // the group answer is still on its way
	h.Press("/")
	h.Type("ui")
	h.Press("enter") // its own group answer is notFound too
	h.Deliver(s...)
	reqs := h.requests()
	last := reqs[len(reqs)-1]
	if h.v.list.Ask.Scope.Group || last.Scope.Group || last.Opt.Name != "ui" || h.v.list.Pager.Loading {
		t.Errorf("scope group %v, last request %+v: rows must be asked again under the query", h.v.list.Ask.Scope.Group, last)
	}
}

func TestQAScopeTwice(t *testing.T) {
	h := newHarness(t, true)
	h.answer = answerByScope
	h.open()
	a := h.Hold("S")
	b := h.Hold("S")
	h.Deliver(a...)
	h.Deliver(b...)
	if h.v.list.Ask.Scope.Group || h.v.list.Pager.Loading || len(h.v.list.Pager.Items) != len(projectPage().Items) {
		t.Errorf("group %v loading %v rows %d", h.v.list.Ask.Scope.Group, h.v.list.Pager.Loading, len(h.v.list.Pager.Items))
	}
}

func TestQAStalePrevAfterDoubleS(t *testing.T) {
	// S S then a later project-scope notFound-ish error must not restore a stale snapshot.
	h := newHarness(t, true)
	h.answer = answerByScope
	h.open()
	h.Press("S", "S")
	h.answer = func(model.Scope, gitlab.ListPackagesOptions) (model.Page[model.Package], error) {
		return model.Page[model.Package]{}, notFound()
	}
	h.Press("r")
	if h.LastToast() == "project is not in a group" {
		t.Errorf("stale snapshot restored on reload of project scope")
	}
}

func TestQAErrorThenMoveThenReload(t *testing.T) {
	h := newHarness(t, true)
	h.open()
	n := len(h.requests())
	h.answer = func(model.Scope, gitlab.ListPackagesOptions) (model.Page[model.Package], error) {
		return model.Page[model.Package]{}, errors.New("boom")
	}
	h.Press("r")
	if len(h.requests()) != n+1 {
		t.Fatal("reload count")
	}
	h.selectRow(len(h.v.list.Pager.Items) - 1)
	h.Press("j", "j", "G")
	if len(h.requests()) != n+1 {
		t.Errorf("moving after an error issued a request")
	}
	h.Press("r")
	if len(h.requests()) != n+2 {
		t.Errorf("r after error issued no request")
	}
}

func TestQATypesReachable(t *testing.T) {
	h := newHarness(t, true)
	h.open()
	seen := map[string]bool{}
	for range 14 {
		h.Press("t")
		seen[h.v.list.Ask.Filter] = true
	}
	for _, ty := range []string{"terraform_module", "golang", "conan"} {
		if !seen[ty] {
			t.Errorf("type %s unreachable", ty)
		}
	}
}

func TestQAMlModelViaSeen(t *testing.T) {
	h := newHarness(t, true)
	h.answer = func(model.Scope, gitlab.ListPackagesOptions) (model.Page[model.Package], error) {
		return model.Page[model.Package]{Total: 1, Items: []model.Package{pkg(1, "ml_model", "m", "1", 0)}}, nil
	}
	h.open()
	got := false
	for range 14 {
		h.Press("t")
		if h.v.list.Ask.Filter == "ml_model" {
			got = true
		}
	}
	if !got {
		t.Errorf("ml_model not reachable via t once seen")
	}
}

func TestSeenTypesSurviveRestoredScope(t *testing.T) {
	h := newHarness(t, true)
	// ml_model only comes back in the unfiltered project list, so after the
	// restore only the undo of the scope toggle can bring it back to the cycle.
	h.answer = func(s model.Scope, o gitlab.ListPackagesOptions) (model.Page[model.Package], error) {
		if s.Group {
			return model.Page[model.Package]{}, notFound()
		}
		if o.Type != "" {
			return model.Page[model.Package]{}, nil
		}
		return model.Page[model.Package]{Total: 1, Items: []model.Package{pkg(1, "ml_model", "m", "1", 0)}}, nil
	}
	h.open()
	h.Press("S") // the group answers notFound: the project list returns
	if h.LastToast() != "project is not in a group" || h.v.list.Ask.Scope.Group {
		t.Fatalf("scope not restored: toast %q", h.LastToast())
	}
	for range 14 {
		h.Press("t")
		if h.v.list.Ask.Filter == "ml_model" {
			return
		}
	}
	t.Error("ml_model seen before S is lost after the restore")
}

func TestQAHostileEverywhere(t *testing.T) {
	h := newHarness(t, true)
	const evil = "\x1b]52;c;ZXZpbA==\x07\x1b[2J\u202e\x9b31m"
	h.answer = func(model.Scope, gitlab.ListPackagesOptions) (model.Page[model.Package], error) {
		p := pkg(1, "npm", "n"+evil, "1.0"+evil, 0)
		p.Ref, p.ProjectPath, p.Author = "r"+evil, "a/b"+evil, "u"+evil
		return model.Page[model.Package]{Total: 1, Items: []model.Package{p}}, nil
	}
	h.open()
	h.Press("/")
	h.Type("q" + strings.ReplaceAll(evil, "\x1b", ""))
	h.Press("enter")
	h.Press("S")
	h.Press("y")
	for _, w := range []int{40, 80, 118} {
		raw := h.v.View(w, 25)
		for _, bad := range []string{"\x1b]", "\x1b[2J", "\x9b", "\a", "\u202e"} {
			if strings.Contains(raw, bad) {
				t.Errorf("width %d: %q on screen", w, bad)
			}
		}
	}
	for _, c := range h.clip.Got {
		for _, bad := range []string{"\x1b", "\a", "\u202e", "\x9b"} {
			if strings.Contains(c, bad) {
				t.Errorf("copied %q", c)
			}
		}
	}
}

func TestQACopyErrorPackageNilClipboard(t *testing.T) {
	h := newHarness(t, true)
	h.v.deps.Clipboard = nil
	h.open()
	h.selectRow(7) // error package
	h.Press("y")
	if h.LastToast() != "package has an error" {
		t.Errorf("toast %q", h.LastToast())
	}
	h.selectRow(0)
	h.Press("y") // must not panic
	if h.LastToast() == "copied install command" {
		t.Errorf("claimed copy with nil clipboard")
	}
}

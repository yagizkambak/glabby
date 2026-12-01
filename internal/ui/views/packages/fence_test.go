package packages

import (
	"testing"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/gitlab"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

func TestScopeBeforeFirstPageNotFound(t *testing.T) {
	h := newHarness(t, true)
	h.answer = personalNamespace
	first := uitest.Msgs(h.v.Init()) // the first page is still on its way
	h.Press("S")                     // the group answers notFound
	if !h.v.list.Pager.Loaded || len(h.v.list.Pager.Items) == 0 || h.v.list.Pager.Loading {
		t.Fatalf("loaded %v rows %d loading %v: nothing was requested again", h.v.list.Pager.Loaded, len(h.v.list.Pager.Items), h.v.list.Pager.Loading)
	}
	h.Deliver(first...)
	if h.v.list.Ask.Scope.Group || len(h.v.list.Pager.Items) != len(projectPage().Items) {
		t.Errorf("late first page changed the view")
	}
}

func TestStaleSnapshotAfterDoubleS(t *testing.T) {
	h := newHarness(t, true)
	h.answer = func(model.Scope, gitlab.ListPackagesOptions) (model.Page[model.Package], error) {
		return model.Page[model.Package]{}, notFound()
	}
	h.v.list.Pager.Loaded = true // rows of an earlier answer
	h.Hold("S")                  // group answer never delivered
	h.Press("S")                 // project answers notFound
	if h.LastToast() == "project is not in a group" || h.v.list.Pager.Err == nil {
		t.Errorf("toast %q err %v: stale snapshot was restored", h.LastToast(), h.v.list.Pager.Err)
	}
}

func TestPageOfEarlierInstanceDropped(t *testing.T) {
	h := newHarness(t, true)
	h.answer = answerByScope
	h.open()
	late := h.Hold("S") // group answer of instance A, seq 2
	b := newView(h.v.deps, func() time.Time { return h.now })
	h.use(b)
	h.open()
	h.Press("r") // B is at seq 2 under scope project
	h.Deliver(late...)
	if b.list.Ask.Scope.Group || len(b.list.Pager.Items) != len(projectPage().Items) || b.list.Pager.Total != 214 {
		t.Errorf("group page of another instance landed: total %d", b.list.Pager.Total)
	}
}

package pipeline

import (
	"slices"
	"strings"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/download/downloadtest"

	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/gitlab/gitlabtest"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

func TestDownloadHintVisibleAt80(t *testing.T) {
	e := newDLEnv(t, true)
	if got := ui.FitHints(e.v.Hints(), 80); !slices.ContainsFunc(got, func(h ui.Hint) bool { return h.Key == "d" && h.Label == "download" }) {
		t.Fatalf("idle: %v", got)
	}
	downloadtest.Block(t, e.mgr)
	if got := ui.FitHints(e.v.Hints(), 80); !slices.ContainsFunc(got, func(h ui.Hint) bool { return h.Key == "d" && h.Label == "cancel download" }) {
		t.Fatalf("running: %v", got)
	}
}

func TestDOffersCancelWithoutJob(t *testing.T) {
	e := newDLEnv(t, true)
	downloadtest.Block(t, e.mgr)
	e.send("h") // upstream cell: no job
	e.send("d")
	if out := uitest.Strip(e.v.View(118, 30)); !strings.Contains(out, "Cancel download?") || e.listCalls() != 0 {
		t.Fatalf("no cancel question (list calls %d):\n%s", e.listCalls(), out)
	}
	v := New(ui.Deps{Client: &gitlabtest.Fake{}, Downloads: e.mgr}, "g/p", 42).(*View) // graph still loading
	nv, _ := v.Update(uitest.Key("d"))
	if !nv.(*View).dl.Active() {
		t.Fatal("a loading graph must still offer to cancel")
	}
}

func TestDetailActionsFitSideBySide(t *testing.T) {
	const line = "enter logs  d download  t tail  r retry  c cancel  p play"
	if w := ansi.StringWidth(line); w != 57 {
		t.Fatalf("line is %d wide", w)
	}
	e := newDLEnv(t, true)
	out := uitest.Strip(e.v.View(dockSideBySideWidth, 40))
	if !hasLine(out, "timeline", "compile") || !strings.Contains(out, line) {
		t.Fatalf("actions line missing or cut at %d columns:\n%s", dockSideBySideWidth, out)
	}
}

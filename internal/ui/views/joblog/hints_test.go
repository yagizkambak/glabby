package joblog

import (
	"slices"
	"strings"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/download/downloadtest"

	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

func TestDownloadHintVisibleAt80(t *testing.T) {
	e := newDLEnv(t, true, fixedState)
	if got := ui.FitHints(e.v.Hints(), 80); !slices.ContainsFunc(got, func(h ui.Hint) bool { return h.Key == "d" && h.Label == "download" }) {
		t.Fatalf("idle: %v", got)
	}
	downloadtest.Block(t, e.mgr)
	if got := ui.FitHints(e.v.Hints(), 80); !slices.ContainsFunc(got, func(h ui.Hint) bool { return h.Key == "d" && h.Label == "cancel download" }) {
		t.Fatalf("running: %v", got)
	}
}

func TestDOffersCancelWithoutJob(t *testing.T) {
	e := newDLEnv(t, true, fixedState)
	downloadtest.Block(t, e.mgr)
	e.v.jobID = 0 // no job to list
	e.send("d")
	if out := uitest.Strip(e.v.View(118, 30)); !strings.Contains(out, "Cancel download?") || e.listCalls() != 0 {
		t.Fatalf("no cancel question (list calls %d):\n%s", e.listCalls(), out)
	}
}

package joblog

import (
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"

	"gitlab.com/yagizkambak/glabby/internal/ui/uitest/viewtest"
)

func TestPasteIsSafe(t *testing.T) {
	d := &viewtest.Driver{View: feed(newView(), fixedState, "hello\n")}
	d.AssertPasteSafe(t, 118, 24, "/")
}

func TestPasteInputAndDraw(t *testing.T) {
	v := press(feed(newView(), fixedState, "hello\n"), "/")
	nv, _ := v.Update(uitest.Paste(uitest.HostilePaste))
	v = nv.(*View)
	if v.input != "abc d e" {
		t.Fatalf("input = %q", v.input)
	}
	// Drawing is safe on its own, whatever reached the buffers.
	v.input = uitest.HostilePaste
	if out := v.searchLine(80); uitest.Dirty(out) {
		t.Fatalf("typing line: %q", out)
	}
	v.searching, v.query = false, uitest.HostilePaste
	if out := v.searchLine(80); uitest.Dirty(out) {
		t.Fatalf("applied line: %q", out)
	}
}

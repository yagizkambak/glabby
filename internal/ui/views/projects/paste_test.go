package projects

import (
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"

	"gitlab.com/yagizkambak/glabby/internal/gitlab/gitlabtest"

	"gitlab.com/yagizkambak/glabby/internal/ui/uitest/viewtest"
)

func TestPasteIsSafe(t *testing.T) {
	d := &viewtest.Driver{View: newTestView(t, &gitlabtest.Fake{})}
	d.AssertPasteSafe(t, 118, 24, "/")
}

func TestPasteInputAndDraw(t *testing.T) {
	v := do(newTestView(t, &gitlabtest.Fake{}), "/")
	nv, _ := v.Update(uitest.Paste(uitest.HostilePaste))
	v = nv.(*View)
	if v.query != "abc d e" {
		t.Fatalf("query = %q", v.query)
	}
	v.query = uitest.HostilePaste
	if out := v.View(118, 24); uitest.Dirty(out) {
		t.Fatalf("frame: %q", out)
	}
	v.searching = false
	if out := v.View(118, 24); uitest.Dirty(out) {
		t.Fatalf("applied frame: %q", out)
	}
}

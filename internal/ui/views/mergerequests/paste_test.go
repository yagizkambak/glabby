package mergerequests

import (
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"

	"gitlab.com/yagizkambak/glabby/internal/gitlab/gitlabtest"

	"gitlab.com/yagizkambak/glabby/internal/ui/uitest/viewtest"
)

func TestPasteIsSafe(t *testing.T) {
	d := &viewtest.Driver{View: sized(loaded(newTestView(&gitlabtest.Fake{}, true), fixtures()), 118, 24)}
	d.AssertPasteSafe(t, 118, 24, "/")
}

func TestPasteInputAndDraw(t *testing.T) {
	v := sized(loaded(newTestView(&gitlabtest.Fake{}, true), fixtures()), 118, 24)
	v = press(v, "/")
	nv, _ := v.Update(uitest.Paste(uitest.HostilePaste))
	v = nv.(*View)
	if v.input.buf != "abc d e" {
		t.Fatalf("buf = %q", v.input.buf)
	}
	v.input.buf = uitest.HostilePaste
	if out := v.View(118, 24); uitest.Dirty(out) {
		t.Fatalf("prompt frame: %q", out)
	}
	v.input, v.query = nil, uitest.HostilePaste
	if out := v.View(118, 24); uitest.Dirty(out) {
		t.Fatalf("chip/no-match frame: %q", out)
	}
}

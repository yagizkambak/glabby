package packages

import (
	"os"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

func TestQAQuickMovesOneRequest(t *testing.T) {
	row := npmRow()
	det := npmDetails()
	vers := append([]model.PackageVersion(nil), det[npmID].Versions...)
	vers = append(vers, model.PackageVersion{ID: pkgID(14), Version: "1.6.9", CreatedAt: epoch.Add(-40 * 24 * time.Hour)})
	for id, d := range det {
		d.Versions = vers
		det[id] = d
	}
	p := row
	p.ID, p.Version = pkgID(14), "1.6.9"
	det[pkgID(14)] = model.PackageDetails{Package: p, Versions: vers, Files: []model.PackageFile{file(1, "x.tgz", 1, "")}}
	h := newDetailHarness(t, row, det, true).open()
	var timers []tea.Msg
	for _, k := range []string{"j", "j", "j", "j", "k", "j", "k", "j"} {
		timers = append(timers, h.Hold(k)...)
	}
	h.Deliver(timers...)
	got := h.requests()
	if len(got) != 2 || got[1] != h.v.shownID() {
		t.Fatalf("quick j/k run: %v shown %q", got, h.v.shownID())
	}
}

func TestQAReloadWhileVersionInFlight(t *testing.T) {
	h := newDetailHarness(t, npmRow(), npmDetails(), true).open()
	inflight := h.Step(h.Hold("j")...) // answer for 1.7.2 is on its way
	h.Press("r")
	h.Deliver(inflight...)
	out := h.Screen(118, 25)
	if !strings.Contains(out, "shop-ui-1.7.2.tgz") {
		t.Errorf("after reload the shown version has no files:\n%s", out)
	}
	if h.v.loading || len(h.v.inflight) != 0 {
		t.Errorf("stuck loading: %v %v", h.v.loading, h.v.inflight)
	}
}

func TestQAMalformedSHAClipboard(t *testing.T) {
	row := genericRow()
	d := genericDetails()[row.ID]
	d.Files = []model.PackageFile{
		file(1, "a.tgz", 4, "$(id)"),
		file(2, "b.tgz", 4, "abc\ndef"),
		file(3, "c.tgz", 4, ""),
	}
	h := newDetailHarness(t, row, map[string]model.PackageDetails{row.ID: d}, true).open()
	h.Press("tab", "Y", "j", "Y", "j", "Y")
	t.Logf("clipboard: %q toasts: %q", h.clip.Got, h.Toasts)
	for _, c := range h.clip.Got {
		if strings.ContainsAny(c, "$\n") {
			t.Errorf("malformed sha256 reached the clipboard: %q", c)
		}
	}
	uitest.CheckScreen(t, h.v.View)
}

func TestQADownloadWrongSHAMalformed(t *testing.T) {
	row := genericRow()
	d := genericDetails()[row.ID]
	d.Files = []model.PackageFile{file(1, "a.tgz", 4, "$(id)")}
	h := newDetailHarness(t, row, map[string]model.PackageDetails{row.ID: d}, true).open()
	h.startDialog()
	h.Deliver(h.Hold("enter")...)
	t.Logf("note %q", h.LastNote())
	if es, _ := os.ReadDir(h.dir); len(es) != 0 {
		t.Errorf("file left: %v", es)
	}
}

func TestQAHundredPlus(t *testing.T) {
	row := npmRow()
	det := npmDetails()
	for id, d := range det {
		d.MoreVersions, d.MoreFiles = true, true
		det[id] = d
	}
	h := newDetailHarness(t, row, det, true).open()
	out := h.Screen(118, 25)
	if !strings.Contains(out, "versions 100+") || !strings.Contains(out, "files 100+") {
		t.Errorf("no 100+:\n%s", out)
	}
	out = h.Screen(80, 25)
	if !strings.Contains(out, "versions 100+") || !strings.Contains(out, "files 100+") {
		t.Errorf("no 100+ at 80:\n%s", out)
	}
}

func TestQAHostileVersionsAndDialog(t *testing.T) {
	row := npmRow()
	det := npmDetails()
	bad := "1.0\x1b]52;c;ZXZpbA==\a" + rlo + "\n9"
	for id, d := range det {
		vs := append([]model.PackageVersion(nil), d.Versions...)
		vs[1].Version = bad
		d.Versions = vs
		d.Files = []model.PackageFile{file(1, "f\x1b[2J"+rlo+"\r\n.tgz", 3, "")}
		det[id] = d
	}
	h := newDetailHarness(t, row, det, true).open()
	h.Press("j")
	h.startDialog()
	for _, w := range []int{80, 118} {
		raw := h.v.View(w, 25)
		for _, b := range []string{"\x1b]", "\x1b[2J", "\a", rlo, "\r"} {
			if strings.Contains(raw, b) {
				t.Errorf("w%d view holds %q", w, b)
			}
		}
	}
	uitest.CheckScreen(t, h.v.View)
}

func TestQANarrowAndTiny(t *testing.T) {
	h := newDetailHarness(t, genericRow(), genericDetails(), false).open()
	for _, w := range []int{1, 2, 80, 99, 100, 200} {
		for _, hg := range []int{3, 19} {
			_ = h.v.View(w, hg)
		}
	}
	uitest.CheckScreen(t, h.v.View)
}

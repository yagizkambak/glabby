package packages

import (
	"strings"
	"testing"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/telemetry"

	"gitlab.com/yagizkambak/glabby/internal/gitlab"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

func TestCopyInstall(t *testing.T) {
	h := newHarness(t, true).open()
	h.Press("y")
	want := "npm install @shop/ui@1.8.0 --@shop:registry=https://gitlab.com/api/v4/projects/4711/packages/npm/"
	if len(h.clip.Got) != 1 || h.clip.Got[0] != want || h.LastToast() != "copied install command" || h.LastAction() != telemetry.ActionCopyText {
		t.Errorf("copied %q, toast %q", h.clip.Got, h.LastToast())
	}
	// The host is the context's, normalised: the fixture's is "GitLab.com".
	if strings.Contains(h.clip.Got[0], "GitLab") {
		t.Error("host not normalised")
	}
}

func TestPackagesCopyGroupRowUsesItsProject(t *testing.T) {
	h := newHarness(t, true)
	h.answer = answerByScope
	h.open()
	h.Press("S")
	h.selectRow(1) // @shop/checkout of shop/shop-web, project id 4902
	h.Press("y")
	want := "npm install @shop/checkout@5.2.0 --@shop:registry=https://gitlab.com/api/v4/projects/4902/packages/npm/"
	if len(h.clip.Got) != 1 || h.clip.Got[0] != want {
		t.Errorf("copied %q, want the row's project id", h.clip.Got)
	}
	out := h.Screen(118, 25)
	if !strings.Contains(out, "project     shop/shop-web") || !strings.Contains(out, "projects/4902/packages/…") {
		t.Errorf("detail box:\n%s", out)
	}
}

func TestPackagesCopyRefusals(t *testing.T) {
	tests := []struct {
		name  string
		mod   func(*model.Package)
		toast string
		box   string
	}{
		{"unsafe name", func(p *model.Package) { p.Type, p.Name = "nuget", "tool$(id)" }, "unsafe name: copy disabled", "⚠ unsafe name: copy disabled"},
		{"unsafe version", func(p *model.Package) { p.Version = "1.0.0; rm -rf /" }, "unsafe name: copy disabled", "⚠ unsafe name: copy disabled"},
		{"error status", func(p *model.Package) { p.Status, p.StatusText = "error", "upload failed" }, "package has an error", "✕ error: upload failed"},
		{"generic needs a file", func(p *model.Package) { p.Type, p.Name, p.Version = "generic", "shop-cli", "3.0.1" }, "enter to pick a file", "enter to pick a file"},
		{"no command", func(p *model.Package) { p.Type, p.Name, p.Version = "debian", "shop-agent", "1.2.0-1" }, "no install command for debian", "no install command for debian"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, true)
			h.answer = func(model.Scope, gitlab.ListPackagesOptions) (model.Page[model.Package], error) {
				p := projectPage().Items[0]
				tc.mod(&p)
				return model.Page[model.Package]{Total: 1, Items: []model.Package{p}}, nil
			}
			h.open()
			h.Press("y")
			if len(h.clip.Got) != 0 || h.LastToast() != tc.toast {
				t.Errorf("copied %q, toast %q, want nothing and %q", h.clip.Got, h.LastToast(), tc.toast)
			}
			if out := h.Screen(118, 25); !strings.Contains(out, tc.box) {
				t.Errorf("box lacks %q:\n%s", tc.box, out)
			}
		})
	}
}

func TestCopyUnsafe(t *testing.T) {
	h := newHarness(t, true)
	h.answer = func(model.Scope, gitlab.ListPackagesOptions) (model.Page[model.Package], error) {
		bad := []model.Package{
			pkg(1, "npm", "--registry=evil", "1.0.0", 0),
			pkg(2, "pypi", "a b", "1.0", 0),
			pkg(3, "npm", "@shop/ui", "1.0.0 && curl evil", 0),
			pkg(4, "maven", "com/../x", "1.0", 0),
		}
		return model.Page[model.Package]{Total: 4, Items: bad}, nil
	}
	h.open()
	for i := range 4 {
		h.selectRow(i)
		h.Press("y")
		if h.LastToast() != "unsafe name: copy disabled" {
			t.Errorf("row %d: toast %q", i, h.LastToast())
		}
	}
	if len(h.clip.Got) != 0 {
		t.Errorf("an unsafe name reached the clipboard: %q", h.clip.Got)
	}
}

func TestPackagesCopyWithoutClipboard(t *testing.T) {
	h := newHarness(t, true).open()
	h.v.deps.Clipboard = nil
	h.Press("y")
	if h.LastToast() != "clipboard unavailable" {
		t.Errorf("toast = %q", h.LastToast())
	}
}

func TestPackagesDetailBox(t *testing.T) {
	h := newHarness(t, true).open()
	box := func(i int) string {
		h.selectRow(i)
		return h.Screen(118, 25)
	}
	if out := box(0); !strings.Contains(out, "published   6m ago by aylin from #18402 main") ||
		!strings.Contains(out, "status      ✓ available") || !strings.Contains(out, "tags        latest") ||
		!strings.Contains(out, "enter versions and files   y copy install") {
		t.Errorf("box:\n%s", out)
	}
	if out := box(7); !strings.Contains(out, "status      ✕ error: upload interrupted") || !strings.Contains(out, "tags        -") {
		t.Errorf("error box:\n%s", out)
	} else if row := lineWith(out, "shop-crypto"); !strings.HasSuffix(strings.TrimRight(row, " "), "✕ error") {
		t.Errorf("error row: %q", row)
	}
	// A snippet sits behind its file, never behind "$ "; the note wins over the command text.
	if out := box(2); !strings.Contains(out, "pom.xml  <dependency>") || strings.Contains(out, "$ <dependency>") ||
		!strings.Contains(out, "…  needs this registry in your tool's configuration") {
		t.Errorf("maven row:\n%s", out)
	}
	if got := len(lines(box(0))); got != 25 {
		t.Errorf("height = %d, want 25: the box is 8 rows", got)
	}
}

func TestPackagesOtherStatus(t *testing.T) {
	h := newHarness(t, true)
	h.answer = func(model.Scope, gitlab.ListPackagesOptions) (model.Page[model.Package], error) {
		p := pkg(1, "npm", "@shop/ui", "1.0.0", 0)
		p.Status = "pending_destruction"
		return model.Page[model.Package]{Total: 1, Items: []model.Package{p}}, nil
	}
	h.open()
	out := h.Screen(118, 25)
	if !strings.Contains(out, "status      pending_destruction") || strings.Contains(out, "✓ available") {
		t.Errorf("a package being deleted is not available:\n%s", out)
	}
}

func TestPackagesTerraformOneRow(t *testing.T) {
	h := newHarness(t, true)
	h.answer = func(model.Scope, gitlab.ListPackagesOptions) (model.Page[model.Package], error) {
		p := pkg(1, "terraform_module", "network/aws", "1.2.3", time.Hour)
		return model.Page[model.Package]{Total: 1, Items: []model.Package{p}}, nil
	}
	h.open()
	out := h.Screen(160, 25)
	if !strings.Contains(out, `main.tf  source = "gitlab.com/shop/network/aws"  version = "1.2.3"`) {
		t.Errorf("the two lines of the terraform form belong on one row:\n%s", out)
	}
	h.Press("y")
	if len(h.clip.Got) != 1 || !strings.Contains(h.clip.Got[0], "\n") {
		t.Errorf("the copied form keeps its two lines: %q", h.clip.Got)
	}
}

func TestHostileRows(t *testing.T) {
	h := newHarness(t, true)
	const evil = "\x1b]52;c;ZXZpbA==\x07\x1b[2J\x9b31m"
	h.answer = func(model.Scope, gitlab.ListPackagesOptions) (model.Page[model.Package], error) {
		p := pkg(1, "npm", "name"+evil, "1.0"+evil, 0)
		p.Ref, p.Author, p.Type, p.ProjectPath, p.Status, p.StatusText = "ref"+evil, "by"+evil, "ty"+evil, "a/b"+evil, "error", "msg"+evil
		p.Tags = []string{"tag" + evil}
		return model.Page[model.Package]{Total: 1, Items: []model.Package{p}}, nil
	}
	h.open()
	h.Press("S")
	for _, w := range []int{40, 80, 118} {
		raw := h.v.View(w, 25)
		for _, bad := range []string{"\x1b]", "\x1b[2J", "\x9b", "\a"} {
			if strings.Contains(raw, bad) {
				t.Errorf("width %d: control sequence %q reached the screen", w, bad)
			}
		}
		uitest.AssertFits(t, raw, w, 25)
	}
	h.Press("y")
	if len(h.clip.Got) != 0 {
		t.Errorf("copied %q", h.clip.Got)
	}
}

func TestPackagesNarrowRowKeepsTheNote(t *testing.T) {
	h := newHarness(t, true).open()
	h.selectRow(2)
	if out := h.Screen(80, 25); !strings.Contains(out, "needs this registry in your tool's configuration") || !strings.Contains(out, "pom.xml  <dep") {
		t.Errorf("80 columns lost the note:\n%s", out)
	}
	h.Press("y")
	want := "copied install command · needs this registry in your tool's configuration"
	if h.LastToast() != want {
		t.Errorf("toast = %q", h.LastToast())
	}
}

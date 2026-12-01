package filedialog

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

func shaOf(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

var testPackage = model.Package{ID: "18455", Name: "shop", Version: "1.4.0", ProjectID: 3}

func serve(body string) Opener {
	return func(model.PackageFile) func(context.Context, int64) (io.ReadCloser, int64, error) {
		return func(context.Context, int64) (io.ReadCloser, int64, error) {
			return io.NopCloser(strings.NewReader(body)), int64(len(body)), nil
		}
	}
}

// packageSrc offers two files of package 18455; both serve "data" and the
// first lists the SHA-256 listed.
func packageSrc(deps ui.Deps, listed string) Source {
	files := []model.PackageFile{
		{ID: 1, Name: "shop-1.4.0-py3-none-any.whl", Size: 4, SHA256: listed},
		{ID: 2, Name: "shop-1.4.0.tar.gz", Size: 21_300_000},
	}
	return Packages(deps, testPackage, files, 0, serve("data"))
}

func TestDialogPresetItems(t *testing.T) {
	e := newEnv(t, nil, nil)
	d := &Dialog{}
	feed(d, d.Open(e.deps, packageSrc(e.deps, shaOf("data"))))
	if !d.Active() {
		t.Fatal("dialog not open")
	}
	if n := len(e.fake.CallNames()); n != 0 {
		t.Fatalf("preset items made %d requests", n)
	}
	if out := uitest.Strip(d.View(100)); !strings.Contains(out, "shop-1.4.0-py3-none-any.whl") || !strings.Contains(out, "→ ~/Downloads/shop-1.4.0-py3-none-any.whl") {
		t.Fatalf("view:\n%s", out)
	}
}

func TestDialogPresetEmptyIsToast(t *testing.T) {
	e := newEnv(t, nil, nil)
	d := &Dialog{}
	msgs := uitest.Msgs(d.Open(e.deps, Source{Title: "Download file", Empty: "no files"}))
	if len(msgs) != 1 || msgs[0] != (ui.ToastMsg{Text: "no files"}) || d.Active() {
		t.Fatalf("msgs=%v active=%v", msgs, d.Active())
	}
}

func TestDialogGoldenPackage(t *testing.T) {
	for _, w := range []int{118, 60} {
		t.Run(fmt.Sprint(w), func(t *testing.T) {
			e := newEnv(t, nil, nil)
			d := &Dialog{}
			feed(d, d.Open(e.deps, packageSrc(e.deps, shaOf("data"))))
			uitest.Golden(t, filepath.Join("testdata", fmt.Sprintf("package-%d.golden", w)), uitest.Strip(d.View(w))+"\n")
		})
	}
}

func TestDialogPackageChecksum(t *testing.T) {
	cases := []struct {
		name, listed string
		want         ui.NotifyMsg
	}{
		{"match", shaOf("data"), ui.NotifyMsg{Text: "saved ~/Downloads/shop-1.4.0-py3-none-any.whl", OK: true}},
		{"mismatch", shaOf("other"), ui.NotifyMsg{Text: "download failed: checksum mismatch"}},
		{"none listed", "", ui.NotifyMsg{Text: "saved ~/Downloads/shop-1.4.0-py3-none-any.whl", OK: true}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, nil, nil)
			d := &Dialog{}
			feed(d, d.Open(e.deps, packageSrc(e.deps, c.listed)))
			msgs := uitest.Msgs(d.Key(uitest.Key("enter")))
			if len(msgs) != 1 || msgs[0] != c.want {
				t.Fatalf("msgs = %v, want %v", msgs, c.want)
			}
		})
	}
}

func TestDialogSavedMarksPackageFile(t *testing.T) {
	e := newEnv(t, nil, nil)
	d := &Dialog{}
	feed(d, d.Open(e.deps, packageSrc(e.deps, shaOf("data"))))
	uitest.Msgs(d.Key(uitest.Key("enter")))
	feed(d, d.Open(e.deps, packageSrc(e.deps, shaOf("data"))))
	out := uitest.Strip(d.View(100))
	if !strings.Contains(out, "✓ saved") || strings.Count(out, "✓ saved") != 1 || !strings.Contains(out, "-1.whl") {
		t.Fatalf("view:\n%s", out)
	}
}

func TestDialogSelect(t *testing.T) {
	files := make([]model.PackageFile, 10)
	for i := range files {
		files[i] = model.PackageFile{ID: i + 1, Name: fmt.Sprintf("f%d.whl", i)}
	}
	cases := []struct {
		name string
		sel  int
		want string // the file enter downloads
	}{{"in range", 8, "f8.whl"}, {"too large", 99, "f9.whl"}, {"negative", -1, "f0.whl"}}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, nil, nil)
			d := &Dialog{}
			feed(d, d.Open(e.deps, Packages(e.deps, testPackage, files, c.sel, serve("x"))))
			if out := uitest.Strip(d.View(100)); !strings.Contains(out, "▌ "+c.want) {
				t.Fatalf("selected row is not %s:\n%s", c.want, out)
			}
			msgs := uitest.Msgs(d.Key(uitest.Key("enter")))
			if want := "saved ~/Downloads/" + c.want; len(msgs) != 1 || msgs[0].(ui.NotifyMsg).Text != want {
				t.Fatalf("msgs = %v, want %s", msgs, want)
			}
		})
	}
}

func TestDialogLoadingDefault(t *testing.T) {
	e := newEnv(t, nil, nil)
	list := func(context.Context) ([]Item, error) { return nil, nil }
	d := &Dialog{}
	d.Open(e.deps, Source{Title: "Download file", List: list})
	if out := uitest.Strip(d.View(100)); !strings.Contains(out, "loading files…") {
		t.Fatalf("view:\n%s", out)
	}
	d.Open(e.deps, Artifacts(e.deps, target()))
	if out := uitest.Strip(d.View(100)); !strings.Contains(out, "loading artifacts…") {
		t.Fatalf("view:\n%s", out)
	}
}

const hostile = "a\x1b[2Jb\x1b]52;c;ZXZpbA==\x07c\r\nd\u0085e\u202ef"

func TestDialogHostileSource(t *testing.T) {
	e := newEnv(t, nil, nil)
	f := model.PackageFile{ID: 1, Name: "x.whl", Size: 1}
	req := Packages(e.deps, testPackage, []model.PackageFile{f}, 0, serve("x")).Items[0].Req
	src := func() Source {
		return Source{
			Title: hostile, Subject: hostile, Lead: hostile, Status: model.StatusSuccess, NoteHead: hostile,
			Loading: hostile, Empty: hostile, ShowType: true,
			List: func(context.Context) ([]Item, error) { return []Item{{Req: req, Type: hostile, Note: hostile}}, nil },
		}
	}
	d := &Dialog{}
	d.Open(e.deps, src())
	check := func(label, out string) {
		t.Helper()
		if strings.ContainsAny(out, "\x1b\x07\r\u0085\u202e") || strings.Contains(out, "ZXZpbA") && strings.Contains(out, "]52") {
			t.Fatalf("%s leaks %q", label, out)
		}
	}
	check("loading", d.View(118))
	feed(d, d.Open(e.deps, src()))
	out := d.View(118)
	check("list", out)
	if !strings.Contains(ansi.Strip(out), "ab") {
		t.Fatalf("text vanished:\n%s", out)
	}
	empty := src()
	empty.List = nil
	msgs := uitest.Msgs(new(Dialog).Open(e.deps, empty))
	if tm, ok := msgs[0].(ui.ToastMsg); len(msgs) != 1 || !ok || strings.ContainsAny(tm.Text, "\x1b\x07\r\n\u0085\u202e") {
		t.Fatalf("toast %v", msgs)
	}
}

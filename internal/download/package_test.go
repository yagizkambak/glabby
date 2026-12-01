package download

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/model"
)

func sumOf(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func TestRunChecksSHA256(t *testing.T) {
	const body = "hello"
	cases := []struct {
		name string
		sum  string
		want error
	}{
		{"match", sumOf(body), nil},
		{"upper-case listed", strings.ToUpper(sumOf(body)), nil},
		{"empty skips the check", "", nil},
		{"mismatch", sumOf("other"), ErrChecksum},
		{"malformed listed hash fails", "not-a-hash", ErrChecksum},
		{"truncated listed hash fails", sumOf(body)[:63], ErrChecksum},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m, dir := newMgr(t, 1<<20)
			r := req(bodyOf(body, 5))
			r.File.SHA256 = c.sum
			path, err := m.Run(r)
			if !errors.Is(err, c.want) {
				t.Fatalf("err = %v, want %v", err, c.want)
			}
			got := entries(t, dir)
			if c.want != nil && (len(got) != 0 || m.Saved(r)) {
				t.Fatalf("mismatch left %v (saved %v)", got, m.Saved(r))
			}
			if c.want == nil && (len(got) != 1 || filepath.Dir(path) != dir) {
				t.Fatalf("saved %q, dir %v", path, got)
			}
		})
	}
}

// TestRunChecksSHA256AfterSize: a body of the wrong length is a size error,
// whatever its hash.
func TestRunChecksSHA256AfterSize(t *testing.T) {
	m, _ := newMgr(t, 1<<20)
	r := req(bodyOf("hello", 9))
	r.File.SHA256 = sumOf("hello")
	if _, err := m.Run(r); !errors.Is(err, errShorter) {
		t.Fatalf("err = %v", err)
	}
}

// TestRunChecksSHA256KeepsSizeErrors: a size error is reported as such,
// whatever the listed hash.
func TestRunChecksSHA256KeepsSizeErrors(t *testing.T) {
	cases := []struct {
		name, body string
		announced  int64
		want       error
	}{
		{"shorter", "hello", 9, errShorter},
		{"longer", "hello world", 5, errLonger},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m, dir := newMgr(t, 1<<20)
			r := req(bodyOf(c.body, c.announced))
			r.File.SHA256 = sumOf("something else")
			if _, err := m.Run(r); !errors.Is(err, c.want) {
				t.Fatalf("err = %v, want %v", err, c.want)
			}
			if got := entries(t, dir); len(got) != 0 {
				t.Fatalf("left %v", got)
			}
		})
	}
}

// endOnClose blocks its first Read until Close, then reports a clean end of
// the body: what a canceled transfer looks like.
type endOnClose struct {
	reading, closed chan struct{}
	once            sync.Once
}

func (b *endOnClose) Read([]byte) (int, error) {
	b.once.Do(func() { close(b.reading) })
	<-b.closed
	return 0, io.EOF
}
func (b *endOnClose) Close() error { return nil }

// TestCancelDuringHashedDownloadStaysCanceled: the partial body hashes to
// something else, but the cause is the cancel, not the checksum.
func TestCancelDuringHashedDownloadStaysCanceled(t *testing.T) {
	m, dir := newMgr(t, 1<<20)
	body := &endOnClose{reading: make(chan struct{}), closed: make(chan struct{})}
	r := req(func(ctx context.Context, _ int64) (io.ReadCloser, int64, error) {
		context.AfterFunc(ctx, func() { close(body.closed) })
		return body, -1, nil
	})
	r.File.SHA256 = sumOf("the whole file")
	go func() {
		<-body.reading
		m.Cancel()
	}()
	if _, err := m.Run(r); !errors.Is(err, ErrCanceled) || errors.Is(err, ErrChecksum) {
		t.Fatalf("err = %v", err)
	}
	if got := entries(t, dir); len(got) != 0 {
		t.Fatalf("left %v", got)
	}
}

func TestPackageFileName(t *testing.T) {
	long := strings.Repeat("a", 300)
	cases := []struct {
		name, file, want string
	}{
		{"wheel", "shop-1.0.0-py3-none-any.whl", "shop-1.0.0-py3-none-any.whl"},
		{"jar", "app-1.2.0.jar", "app-1.2.0.jar"},
		{"tarball", "shop-1.0.tar.gz", "shop-1.0.tar.gz"},
		{"upper case ext", "A.WHL", "A.WHL"},
		{"unknown ext stays in the name", "tool.exe", "tool.exe.bin"},
		{"bin", "x.bin", "x.bin"},
		{"dangerous ext", "tool.lnk", "tool.lnk.bin"},
		{"traversal", "../../etc/passwd.zip", "etc-passwd.zip"},
		{"shell", "a;rm -rf $HOME`x`.jar", "a-rm--rf-HOME-x.jar"},
		{"escape", "x\x1b[31m.whl", "x-31m.whl"},
		{"dot part", "evil.part", "evil.part.bin"},
		{"dot part after a listed ext", "x.whl.part", "x.whl.part.bin"},
		{"plus kept", "torch-2.1.0+cu118-cp311-cp311-linux_x86_64.whl", "torch-2.1.0+cu118-cp311-cp311-linux_x86_64.whl"},
		{"dash runs kept", "a--b-1.0.jar", "a--b-1.0.jar"},
		{"other runs squeezed", "a;;b  c.jar", "a-b-c.jar"},
		{"180 bytes", strings.Repeat("a", 170) + "-1.0.whl", strings.Repeat("a", 170) + "-1.0.whl"},
		{"signature", "x-1.0-py3-none-any.whl.asc", "x-1.0-py3-none-any.whl.asc"},
		{"reserved two-part ext", "nul.tar.gz", "_nul.tar.gz"},
		{"leading plus", "+x.jar", "x.jar"},
		{"leading dots", "...hidden.jar", "hidden.jar"},
		{"leading dash", "--flag.jar", "flag.jar"},
		{"only an ext", ".whl", "package-9.whl"},
		{"dots", "..", "package-9.bin"},
		{"empty", "", "package-9.bin"},
		{"reserved", "con.jar", "_con.jar"},
		{"reserved with dot", "NUL.txt.whl", "_NUL.txt.whl"},
		{"300 bytes", long + ".jar", strings.Repeat("a", maxPkgBase) + ".jar"},
		{"300 bytes reserved", "con." + long + ".jar", "_con." + strings.Repeat("a", maxPkgBase-len("_con.")) + ".jar"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := PackageFile("gitlab.com", model.Package{ID: "1", ProjectID: 3}, model.PackageFile{ID: 9, Name: c.file})
			got := f.Base + f.Ext
			if c.want != "" && got != c.want {
				t.Fatalf("name = %q, want %q", got, c.want)
			}
			checkSafeName(t, f)
		})
	}
}

// checkSafeName: whatever the server sent, the name is one path element of
// [A-Za-z0-9._-], within the cap, never ending in .part.
const safeSet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._+-"

func checkSafeName(t *testing.T, f File) {
	t.Helper()
	name := f.Base + f.Ext
	if len(f.Base) > maxPkgBase || f.Base == "" || strings.HasSuffix(name, partExt) || strings.TrimLeft(name, ".-") != name {
		t.Fatalf("unsafe name %q", name)
	}
	for _, c := range []byte(name) {
		if !strings.ContainsRune(safeSet, rune(c)) {
			t.Fatalf("unsafe byte %q in %q", c, name)
		}
	}
	if safeBase(f.Base) != f.Base {
		t.Fatalf("reserved name %q", name)
	}
}

// savedAfterRun runs base, then reports Saved for every variant, in order.
func savedAfterRun(t *testing.T, base File, variants ...File) []bool {
	t.Helper()
	m, _ := newMgr(t, 1<<20)
	if _, err := m.Run(Request{File: base, Open: bodyOf("data", 4)}); err != nil {
		t.Fatal(err)
	}
	out := make([]bool, len(variants))
	for i, v := range variants {
		out[i] = m.Saved(Request{File: v})
	}
	return out
}

func TestArtifactFileKey(t *testing.T) {
	art := model.Artifact{Name: "artifacts.zip", Type: "archive"}
	file := func(host, project string, id int, a model.Artifact) File {
		return ArtifactFile(host, project, "package", id, a)
	}
	base := file("gitlab.com", "g/shop", 7, art)
	variants := []struct {
		name string
		f    File
		same bool
	}{
		{"identical", file("gitlab.com", "g/shop", 7, art), true},
		{"host", file("other.example", "g/shop", 7, art), false},
		{"project", file("gitlab.com", "g/other", 7, art), false},
		{"job id (artifacts.zip of two jobs)", file("gitlab.com", "g/shop", 8, art), false},
		{"type", file("gitlab.com", "g/shop", 7, model.Artifact{Name: "artifacts.zip", Type: "junit"}), false},
		{"name", file("gitlab.com", "g/shop", 7, model.Artifact{Name: "b.zip", Type: "archive"}), false},
	}
	checkKeys(t, base, variants)
}

func TestPackageFileKey(t *testing.T) {
	pkg := model.Package{ID: "5", ProjectID: 3}
	pf := model.PackageFile{ID: 1, Name: "a.whl"}
	file := func(host string, p model.Package, f model.PackageFile) File { return PackageFile(host, p, f) }
	base := file("gitlab.com", pkg, pf)
	variants := []struct {
		name string
		f    File
		same bool
	}{
		{"identical", file("gitlab.com", pkg, pf), true},
		{"host", file("other.example", pkg, pf), false},
		{"project", file("gitlab.com", model.Package{ID: "5", ProjectID: 4}, pf), false},
		{"package (same file name)", file("gitlab.com", model.Package{ID: "6", ProjectID: 3}, pf), false},
		{"file id", file("gitlab.com", pkg, model.PackageFile{ID: 2, Name: "a.whl"}), false},
	}
	checkKeys(t, base, variants)
}

func checkKeys(t *testing.T, base File, variants []struct {
	name string
	f    File
	same bool
},
) {
	t.Helper()
	fs := make([]File, len(variants))
	for i, v := range variants {
		fs[i] = v.f
	}
	for i, got := range savedAfterRun(t, base, fs...) {
		if got != variants[i].same {
			t.Errorf("%s: Saved = %v, want %v", variants[i].name, got, variants[i].same)
		}
	}
}

func TestPackageFileFields(t *testing.T) {
	a := PackageFile("h", model.Package{ID: "5", ProjectID: 3}, model.PackageFile{ID: 1, Name: "a.whl", Size: 7, SHA256: "ab"})
	if a.Display != "a.whl" || a.Size != 7 || a.SHA256 != "ab" {
		t.Fatalf("file = %+v", a)
	}
}

func TestPackageExtensions(t *testing.T) {
	for name, want := range map[string]string{
		"a.html": ".html", "a.nupkg": ".nupkg", "a.tar.gz": ".tar.gz", "a.md5": ".md5",
		"a.json": ".json", "a.whl.lnk": ".bin", "a.url": ".bin",
	} {
		if got := extensionIn(name, packageAllowed); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
	if got := extension("a.whl", "junit"); got != ".bin" {
		t.Errorf("a job artifact must not keep a package extension: %q", got)
	}
}

// TestManagerRefusesUnsafeFile: whatever builds a File, the manager creates
// nothing for a name that is not one clean, safe file name.
func TestManagerRefusesUnsafeFile(t *testing.T) {
	cases := []struct {
		name      string
		base, ext string
	}{
		{"path separator", "sub/x", ".zip"},
		{"backslash", `sub\x`, ".zip"},
		{"leading dot", ".bashrc", ".zip"},
		{"leading dash", "-x", ".zip"},
		{"empty base", "", ".zip"},
		{"over-long", strings.Repeat("a", maxPkgBase+1), ".zip"},
		{"unclean", "a b", ".zip"},
		{"control byte", "a\x1bb", ".zip"},
		{"reserved", "con", ".zip"},
		{"unlisted ext", "x", ".exe"},
		{"empty ext", "x", ""},
		{"ext without dot", "x", "zip"},
		{"half-listed ext", "x", ".zip.lnk"},
		{"part ext", "x", ".part"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m, dir := newMgr(t, 1<<20)
			r := Request{File: File{Key: "k", Base: c.base, Ext: c.ext}, Open: bodyOf("data", 4)}
			if _, err := m.Target(r); err == nil || strings.Contains(err.Error(), dir) {
				t.Fatalf("Target err = %v", err)
			}
			if _, err := m.Run(r); !errors.Is(err, errBadName) || strings.Contains(err.Error(), dir) {
				t.Fatalf("Run err = %v", err)
			}
			if got := entries(t, dir); len(got) != 0 {
				t.Fatalf("created %v", got)
			}
		})
	}
}

// TestBaseCapLeavesRoom: the longest file name the manager can create, with a
// two-part extension of 8+8 characters, "-99" and ".part", fits 255 bytes.
func TestBaseCapLeavesRoom(t *testing.T) {
	longest := maxPkgBase + len(".12345678.12345678") + len("-99") + len(partExt)
	if longest > 255 {
		t.Fatalf("longest name is %d bytes", longest)
	}
}

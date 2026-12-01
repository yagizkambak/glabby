package download

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/model"
)

func runtimeUnix() bool { return runtime.GOOS != "windows" }

func TestTargetNames(t *testing.T) {
	tests := []struct {
		name string
		r    Request
		want string
	}{
		{"plain", areq("g/shop-api", "package", 18455, model.Artifact{Name: "a.zip", Type: "archive"}), "shop-api-package-18455.zip"},
		{"junit", areq("g/shop-api", "package", 18455, model.Artifact{Name: "r.xml.gz", Type: "junit"}), "shop-api-package-18455-junit.xml.gz"},
		{"hostile", areq("../../etc", "a/b\\c:d\x1b[31m ..", 1, model.Artifact{Name: "x/../y.ZIP;rm", Type: "archive"}), "etc-a-b-c-d-31m-1.bin"},
		{"turkish", areq("g/şirket", "derle ğüş", 2, model.Artifact{Name: "ç.zip", Type: "archive"}), "irket-derle-2.zip"},
		{"dots", areq("g/p", "..", 3, model.Artifact{Name: "..", Type: "archive"}), "p-3.bin"},
		{"long ext", areq("g/p", "j", 4, model.Artifact{Name: "a.verylongext", Type: "archive"}), "p-j-4.bin"},
		{"empty project", areq("", "j", 5, model.Artifact{Name: "a.zip", Type: "archive"}), "j-5.zip"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := New(t.TempDir(), true, 1)
			got, err := m.Target(tc.r)
			if err != nil {
				t.Fatal(err)
			}
			if filepath.Base(got) != tc.want || filepath.Dir(got) != m.dir {
				t.Fatalf("got %s, want %s", got, tc.want)
			}
		})
	}
}

func TestTargetLongJobName(t *testing.T) {
	m := New(t.TempDir(), true, 1)
	r := areq("g/p", strings.Repeat("j", 300), 99, model.Artifact{Name: "a.zip", Type: "junit"})
	got, err := m.Target(r)
	if err != nil {
		t.Fatal(err)
	}
	base := strings.TrimSuffix(filepath.Base(got), ".zip")
	if len(base) != maxBase || !strings.HasSuffix(base, "-99-junit") {
		t.Fatalf("base = %q (%d)", base, len(base))
	}
}

func TestTargetSuffix(t *testing.T) {
	dir := t.TempDir()
	m := New(dir, true, 1)
	r := areq("g/p", "j", 1, model.Artifact{Name: "a.tar.gz", Type: "archive"})
	for i := range 100 {
		got, err := m.Target(r)
		if err != nil {
			t.Fatalf("i=%d: %v", i, err)
		}
		want := "p-j-1.tar.gz"
		if i > 0 {
			want = "p-j-1-" + strconv.Itoa(i) + ".tar.gz"
		}
		if filepath.Base(got) != want {
			t.Fatalf("i=%d: got %s", i, got)
		}
		name := got
		if i == 3 { // a stale .part also counts as taken
			name += partExt
		}
		if err := os.WriteFile(name, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := m.Target(r); err == nil {
		t.Fatal("expected error after -99")
	}
}

func TestTargetMissingConfiguredDir(t *testing.T) {
	m := New(filepath.Join(t.TempDir(), "nope"), true, 1)
	if _, err := m.Target(areq("", "", 1, model.Artifact{})); !errors.Is(err, ErrNoDir) {
		t.Fatalf("err = %v", err)
	}
	f := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(f, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(f, true, 1).Target(areq("", "", 1, model.Artifact{})); !errors.Is(err, ErrNoDir) {
		t.Fatalf("file err = %v", err)
	}
}

func TestTargetDefaultDirCreated(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Downloads")
	m := New(dir, false, 1<<20)
	got, err := m.Target(areq("", "", 1, model.Artifact{}))
	if err != nil || filepath.Dir(got) != dir {
		t.Fatalf("target = %q %v", got, err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Target created the directory: %v", err)
	}
	body := func(context.Context, int64) (io.ReadCloser, int64, error) {
		return io.NopCloser(strings.NewReader("x")), 1, nil
	}
	if _, err := m.Run(withOpen(areq("", "", 1, model.Artifact{Name: "a.zip"}), body)); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() || (runtimeUnix() && st.Mode().Perm() != 0o700) {
		t.Fatalf("stat = %v %v", st, err)
	}
}

func TestTargetExpandsHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if err := os.Mkdir(filepath.Join(home, "dl"), 0o700); err != nil {
		t.Fatal(err)
	}
	got, err := New("~/dl", true, 1).Target(areq("p", "j", 1, model.Artifact{}))
	if err != nil || filepath.Dir(got) != filepath.Join(home, "dl") {
		t.Fatalf("got %s, %v", got, err)
	}
}

func TestDefaultDir(t *testing.T) {
	env := map[string]string{"XDG_DOWNLOAD_DIR": "/x/dl"}
	if got := DefaultDir(func(k string) string { return env[k] }, "/home/u"); got != "/x/dl" {
		t.Fatal(got)
	}
	if got := DefaultDir(func(string) string { return "" }, "/home/u"); got != filepath.Join("/home/u", "Downloads") {
		t.Fatal(got)
	}
	if got := DefaultDir(func(string) string { return "" }, ""); got != "" {
		t.Fatal(got)
	}
}

func TestTargetHostileLengths(t *testing.T) {
	long := strings.Repeat("a", 300)
	r := areq("g/"+long, long, 1<<40, model.Artifact{Name: long + ".zip", Type: long})
	m := New(t.TempDir(), true, 1)
	got, err := m.Target(r)
	if err != nil {
		t.Fatal(err)
	}
	base := strings.TrimSuffix(filepath.Base(got), ".zip")
	if len(base) > maxBase || !strings.Contains(base, "-1099511627776-"+strings.Repeat("a", 32)) {
		t.Fatalf("base = %q (%d)", base, len(base))
	}
}

func TestReservedNames(t *testing.T) {
	for in, want := range map[string]string{"con": "_con", "CoM1.x": "_CoM1.x", "lpt9": "_lpt9", "nul.txt": "_nul.txt", "console": "console", "com0": "com0", "a.con": "a.con"} {
		if got := safeBase(in); got != want {
			t.Errorf("safeBase(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTakenReturnsOtherErrors(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	if _, err := taken(root, "a\x00b"); err == nil {
		t.Fatal("expected error")
	}
}

func TestTargetRelativeDir(t *testing.T) {
	for _, d := range []string{"downloads", "./x", `~\x`} {
		if runtime.GOOS == "windows" && strings.HasPrefix(d, "~") {
			continue
		}
		if _, err := New(d, true, 1).Target(areq("", "", 1, model.Artifact{})); err == nil || errors.Is(err, ErrNoDir) || !strings.Contains(err.Error(), "absolute path") {
			t.Errorf("%q: err = %v", d, err)
		}
	}
}

func TestTargetReservedBase(t *testing.T) {
	m := New(t.TempDir(), true, 1)
	r := areq("x/con.x", "", 7, model.Artifact{Name: "a.zip"})
	got, err := m.Target(r)
	if err != nil || !strings.HasPrefix(filepath.Base(got), "_con.x-7") {
		t.Fatalf("got %s, %v", got, err)
	}
	r = areq("x/con.x", strings.Repeat("j", 300), 7, model.Artifact{Name: "a.zip"})
	got, _ = m.Target(r)
	if base := strings.TrimSuffix(filepath.Base(got), ".zip"); len(base) != maxBase || !strings.HasPrefix(base, "_con.x-") {
		t.Fatalf("base = %q (%d)", base, len(base))
	}
}

func TestBareUnwrapsPathAndLinkErrors(t *testing.T) {
	for _, err := range []error{
		&os.PathError{Op: "open", Path: "/secret/dir", Err: fs.ErrPermission},
		&os.LinkError{Op: "rename", Old: "/secret/a", New: "/secret/b", Err: fs.ErrPermission},
	} {
		if got := bare(err); got.Error() != fs.ErrPermission.Error() {
			t.Errorf("bare(%T) = %v", err, got)
		}
	}
}

// areq is a job artifact request without a transfer.
func areq(project, job string, id int, a model.Artifact) Request {
	return Request{File: ArtifactFile("", project, job, id, a)}
}

func withOpen(r Request, open func(context.Context, int64) (io.ReadCloser, int64, error)) Request {
	r.Open = open
	return r
}

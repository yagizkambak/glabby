package download

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/model"
)

const planned = "shop-api-package-7"

func TestExtensionAllowList(t *testing.T) {
	cases := []struct{ name, typ, want string }{
		{"a.url", "", ".bin"},
		{"a.scf", "", ".bin"},
		{"a.lnk", "", ".bin"},
		{"a.desktop", "", ".bin"},
		{"a.exe", "", ".bin"},
		{"a.zip.lnk", "", ".bin"},
		{"a.zip.part", "", ".bin"},
		{"a.part", "", ".bin"},
		{"a.ZIP", "", ".ZIP"},
		{"a.tar.gz", "", ".tar.gz"},
		{"a.xml.gz", "", ".xml.gz"},
		{"a.whl", "", ".bin"},
		{"a.html", "junit", ".bin"},
		{"a.jar", "", ".bin"},
		{"a.xml", "junit", ".xml"},
		{"a.xml", "archive", ".bin"},
		{"a.xml.gz", "archive", ".gz"},
		{"a.foo.zip", "", ".zip"},
		{"app-1.2.0.zip", "archive", ".zip"},
		{"x.lnk.zip", "archive", ".zip"},
		{"a", "", ".bin"},
	}
	for _, c := range cases {
		if got := extension(c.name, c.typ); got != c.want {
			t.Errorf("extension(%q, %q) = %q, want %q", c.name, c.typ, got, c.want)
		}
	}
}

func TestArchiveNamedXMLIsBin(t *testing.T) {
	m, dir := newMgr(t, 100)
	r := req(bodyOf("hello", 5))
	r.File = ArtifactFile("gitlab.com", "g/shop-api", "package", 7, model.Artifact{Name: "a.xml", Type: "archive"})
	want := planned + ".bin"
	if got, err := m.Target(r); err != nil || filepath.Base(got) != want {
		t.Fatalf("Target = %q, %v", got, err)
	}
	got, err := m.Run(r)
	if err != nil || filepath.Base(got) != want {
		t.Fatalf("Run = %q, %v", got, err)
	}
	if e := entries(t, dir); len(e) != 1 {
		t.Fatalf("left %v", e)
	}
}

// swapFile replaces name with a file of other content (delete + recreate).
func swapFile(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Error(err)
	}
	if err := os.WriteFile(path, []byte("theirs"), 0o600); err != nil {
		t.Error(err)
	}
}

func skipWindows(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("an open file cannot be replaced")
	}
}

func requireForeign(t *testing.T, dir string) {
	t.Helper()
	got := entries(t, dir)
	if len(got) == 0 {
		t.Fatal("the foreign file is gone")
	}
	for _, n := range got {
		if b, _ := os.ReadFile(filepath.Join(dir, n)); string(b) != "theirs" {
			t.Fatalf("%s = %q, want the foreign file", n, b)
		}
	}
}

func TestFinishNeverOverwrites(t *testing.T) {
	m, dir := newMgr(t, 100)
	victim := filepath.Join(dir, planned+".zip")
	var seen []string
	m.link = func(root *os.Root, oldname, newname string) error {
		seen = append(seen, newname)
		if len(seen) == 1 { // appears between the check and the link
			if err := os.WriteFile(victim, []byte("precious"), 0o600); err != nil {
				t.Error(err)
			}
		}
		return root.Link(oldname, newname)
	}
	path, err := m.Run(req(bodyOf("hello", 5)))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{planned + ".zip", planned + "-1.zip"}; strings.Join(seen, ",") != strings.Join(want, ",") {
		t.Fatalf("link saw %v, want %v", seen, want)
	}
	if got, _ := os.ReadFile(victim); string(got) != "precious" {
		t.Fatalf("victim overwritten: %q", got)
	}
	if got, _ := os.ReadFile(path); filepath.Base(path) != planned+"-1.zip" || string(got) != "hello" {
		t.Fatalf("path %s content %q", path, got)
	}
	if got := entries(t, dir); len(got) != 2 {
		t.Fatalf("left %v", got)
	}
}

func TestFinishRefusesSwappedPartAfterSync(t *testing.T) {
	skipWindows(t)
	m, dir := newMgr(t, 100)
	m.sync = func(f *os.File) error {
		err := f.Sync()
		swapFile(t, f.Name())
		return err
	}
	_, err := m.Run(req(bodyOf("hello", 5)))
	if !errors.Is(err, errChanged) || strings.Contains(err.Error(), dir) {
		t.Fatalf("err = %v", err)
	}
	requireForeign(t, dir)
}

func TestFinishRefusesSwapInsideLink(t *testing.T) {
	skipWindows(t)
	m, dir := newMgr(t, 100)
	m.link = func(root *os.Root, oldname, newname string) error {
		swapFile(t, filepath.Join(dir, oldname))
		return root.Link(oldname, newname)
	}
	_, err := m.Run(req(bodyOf("hello", 5)))
	if !errors.Is(err, errChanged) {
		t.Fatalf("err = %v", err)
	}
	requireForeign(t, dir)
}

func TestSwapThenSyncErrorKeepsForeignFile(t *testing.T) {
	skipWindows(t)
	m, dir := newMgr(t, 100)
	m.sync = func(f *os.File) error {
		swapFile(t, f.Name())
		return errors.New("disk full")
	}
	if _, err := m.Run(req(bodyOf("hello", 5))); err == nil {
		t.Fatal("no error")
	}
	requireForeign(t, dir)
}

func TestFinishAlwaysExistsGivesNoFreeName(t *testing.T) {
	m, dir := newMgr(t, 100)
	tries := 0
	m.link = func(*os.Root, string, string) error { tries++; return fs.ErrExist }
	_, err := m.Run(req(bodyOf("hello", 5)))
	if err == nil || err.Error() != "no free file name" || tries != maxSuffix+1 {
		t.Fatalf("err = %v after %d tries", err, tries)
	}
	if got := entries(t, dir); len(got) != 0 {
		t.Fatalf("left %v", got)
	}
}

func TestFinishFallsBackToRename(t *testing.T) {
	m, dir := newMgr(t, 100)
	if err := os.WriteFile(filepath.Join(dir, planned+".zip"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.link = func(_ *os.Root, _, newname string) error {
		// planned starts at -1; the name is taken meanwhile, so the series goes on at -2
		if newname == planned+"-1.zip" {
			_ = os.Remove(filepath.Join(dir, planned+".zip")) // a freed lower name is not reused
			if err := os.WriteFile(filepath.Join(dir, newname), []byte("new"), 0o600); err != nil {
				t.Error(err)
			}
		}
		return syscall.EPERM
	}
	path, err := m.Run(req(bodyOf("hello", 5)))
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); filepath.Base(path) != planned+"-2.zip" || string(got) != "hello" {
		t.Fatalf("path %s content %q", path, got)
	}
	if got := entries(t, dir); len(got) != 2 {
		t.Fatalf("left %v", got)
	}
}

func TestFallbackKeepsTheSameLimit(t *testing.T) {
	m, dir := newMgr(t, 100)
	m.link = func(*os.Root, string, string) error {
		for i := 0; i <= maxSuffix; i++ {
			name := suffixed(planned, ".zip", i)
			if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
				t.Error(err)
			}
		}
		return syscall.ENOSYS
	}
	_, err := m.Run(req(bodyOf("hello", 5)))
	if err == nil || err.Error() != "no free file name" {
		t.Fatalf("err = %v", err)
	}
	if got := entries(t, dir); len(got) != maxSuffix+1 {
		t.Fatalf("left %d entries, want only the %d foreign ones", len(got), maxSuffix+1)
	}
}

func TestFallbackRefusesSwappedPart(t *testing.T) {
	skipWindows(t)
	m, dir := newMgr(t, 100)
	m.link = func(_ *os.Root, oldname, _ string) error {
		swapFile(t, filepath.Join(dir, oldname))
		return syscall.EXDEV
	}
	_, err := m.Run(req(bodyOf("hello", 5)))
	if !errors.Is(err, errChanged) {
		t.Fatalf("err = %v", err)
	}
	requireForeign(t, dir) // the placeholder was ours and is gone
}

func TestUnexpectedLinkErrorPublishesNothing(t *testing.T) {
	m, dir := newMgr(t, 100)
	m.link = func(*os.Root, string, string) error { return errors.New("boom") }
	_, err := m.Run(req(bodyOf("hello", 5)))
	if err == nil || !strings.HasPrefix(err.Error(), "link file: ") {
		t.Fatalf("err = %v", err)
	}
	if got := entries(t, dir); len(got) != 0 {
		t.Fatalf("left %v", got)
	}
}

func TestRemoveFailingAfterLinkIsRetried(t *testing.T) {
	m, dir := newMgr(t, 100)
	calls := 0
	m.remove = func(root *os.Root, name string) error {
		calls++
		if calls == 1 {
			return errors.New("busy")
		}
		return root.Remove(name)
	}
	path, err := m.Run(req(bodyOf("hello", 5)))
	if err != nil {
		t.Fatal(err)
	}
	if got := entries(t, dir); len(got) != 1 || filepath.Base(path) != got[0] || calls != 2 {
		t.Fatalf("left %v after %d removals", got, calls)
	}
}

func TestCloseErrorUnpublishes(t *testing.T) {
	m, dir := newMgr(t, 100)
	m.sync = func(f *os.File) error { // closing early makes the later Close fail
		err := f.Sync()
		_ = f.Close()
		return err
	}
	if _, err := m.Run(req(bodyOf("hello", 5))); err == nil {
		t.Fatal("no error")
	}
	if got := entries(t, dir); len(got) != 0 {
		t.Fatalf("left %v", got)
	}
}

func TestFreeNameKeepsIndex(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	if err := os.WriteFile(filepath.Join(dir, "a.zip"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if n, i, err := freeName(root, "a", ".zip"); err != nil || n != "a-1.zip" || i != 1 {
		t.Fatalf("%s %d %v", n, i, err)
	}
}

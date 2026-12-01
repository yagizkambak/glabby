package fsutil

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// writeFollowing resolves path and writes the file behind it.
func writeFollowing(path string, data []byte) error {
	t, err := ResolveLink(path)
	if err != nil {
		return err
	}
	return t.WriteFile(data, 0o600)
}

func link(t *testing.T, target, name string) {
	t.Helper()
	if err := os.Symlink(target, name); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func isLink(t *testing.T, p string) bool {
	t.Helper()
	fi, err := os.Lstat(p)
	return err == nil && fi.Mode()&os.ModeSymlink != 0
}

// leftovers lists temp files a failed or finished write left in dir.
func leftovers(t *testing.T, dir string) []string {
	t.Helper()
	m, _ := filepath.Glob(filepath.Join(dir, ".tmp-*"))
	return m
}

func TestFollowingLinksPlainFileBehavesAsAtomic(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "config.yaml")
	if err := writeFollowing(p, []byte("a")); err != nil {
		t.Fatal(err)
	}
	if read(t, p) != "a" || isLink(t, p) {
		t.Fatalf("plain write wrong: %q", read(t, p))
	}
}

// linkCase is one way to link a file in app to a file in dotfiles; make returns
// the link and the final target.
type linkCase struct {
	name string
	make func(t *testing.T, app, dotfiles string) (l, target string)
}

var linkCases = []linkCase{
	{"absolute", func(t *testing.T, app, dot string) (string, string) {
		l, tgt := filepath.Join(app, "abs.yaml"), filepath.Join(dot, "glabby.yaml")
		link(t, tgt, l)
		return l, tgt
	}},
	{"relative", func(t *testing.T, app, dot string) (string, string) {
		l := filepath.Join(app, "rel.yaml")
		link(t, filepath.Join("..", "dotfiles", "glabby.yaml"), l)
		return l, filepath.Join(dot, "glabby.yaml")
	}},
	{"chain", func(t *testing.T, app, dot string) (string, string) {
		link(t, "../dotfiles/glabby.yaml", filepath.Join(app, "mid.yaml"))
		l := filepath.Join(app, "chain.yaml")
		link(t, "mid.yaml", l) // relative to the directory of the link that holds it
		return l, filepath.Join(dot, "glabby.yaml")
	}},
	{"chain across directories", func(t *testing.T, app, dot string) (string, string) {
		// far.yaml -> ../dotfiles/hop.yaml -> sub/final.yaml (relative to dotfiles/)
		if err := os.Mkdir(filepath.Join(dot, "sub"), 0o755); err != nil { //nolint:gosec // test dir
			t.Fatal(err)
		}
		link(t, "sub/final.yaml", filepath.Join(dot, "hop.yaml"))
		l := filepath.Join(app, "far.yaml")
		link(t, "../dotfiles/hop.yaml", l)
		return l, filepath.Join(dot, "sub", "final.yaml")
	}},
}

func TestFollowingLinksWritesToTargetAndKeepsLink(t *testing.T) {
	for _, tc := range linkCases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			dotfiles, app := filepath.Join(root, "dotfiles"), filepath.Join(root, "app")
			for _, d := range []string{dotfiles, app} {
				if err := os.Mkdir(d, 0o755); err != nil { //nolint:gosec // test dirs
					t.Fatal(err)
				}
			}
			l, tgt := tc.make(t, app, dotfiles)
			if err := os.WriteFile(tgt, []byte("old"), 0o644); err != nil { //nolint:gosec // a typical dotfile mode
				t.Fatal(err)
			}
			if err := writeFollowing(l, []byte("new "+tc.name)); err != nil {
				t.Fatal(err)
			}
			checkFollowed(t, l, tgt, "new "+tc.name, app)
		})
	}
}

// checkFollowed asserts the data is in target, the link is intact and no temp
// file is left in either directory.
func checkFollowed(t *testing.T, l, tgt, want, appDir string) {
	t.Helper()
	if !isLink(t, l) {
		t.Error("the link was replaced by a file")
	}
	if got := read(t, tgt); got != want {
		t.Errorf("target = %q", got)
	}
	for _, d := range []string{filepath.Dir(tgt), appDir} {
		if m := leftovers(t, d); len(m) != 0 {
			t.Errorf("temp files left in %s: %v", filepath.Base(d), m)
		}
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(tgt); fi.Mode().Perm() != 0o600 {
			t.Errorf("target mode = %v", fi.Mode().Perm())
		}
	}
}

// ".." after a symlinked directory is resolved by the OS, not lexically.
func TestFollowingLinksDotDotThroughSymlinkedDir(t *testing.T) {
	root := t.TempDir()
	realDir := filepath.Join(root, "real", "deep")
	if err := os.MkdirAll(realDir, 0o755); err != nil { //nolint:gosec // test dirs
		t.Fatal(err)
	}
	link(t, realDir, filepath.Join(root, "via"))
	if err := os.WriteFile(filepath.Join(root, "real", "f.yaml"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	l := filepath.Join(root, "config.yaml")
	link(t, "via/../f.yaml", l) // via -> real/deep, so this is real/f.yaml
	if err := writeFollowing(l, []byte("new")); err != nil {
		t.Fatal(err)
	}
	if read(t, filepath.Join(root, "real", "f.yaml")) != "new" {
		t.Error("the file behind the symlinked directory was not written")
	}
}

func TestFollowingLinksDangling(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "dot"), 0o755); err != nil { //nolint:gosec // test dir
		t.Fatal(err)
	}
	l := filepath.Join(root, "config.yaml")
	link(t, "dot/new.yaml", l)
	if err := writeFollowing(l, []byte("x")); err != nil {
		t.Fatal(err)
	}
	if read(t, filepath.Join(root, "dot", "new.yaml")) != "x" || !isLink(t, l) {
		t.Error("dangling link with an existing directory did not create its target")
	}

	l2 := filepath.Join(root, "other.yaml")
	link(t, "nodir/deeper/new.yaml", l2)
	err := writeFollowing(l2, []byte("x"))
	if !errors.Is(err, ErrNoTargetDir) {
		t.Fatalf("err = %v, want ErrNoTargetDir", err)
	}
	if _, serr := os.Stat(filepath.Join(root, "nodir")); !errors.Is(serr, os.ErrNotExist) {
		t.Error("the target directory was created")
	}
}

func TestFollowingLinksLoopAndNonRegularTargets(t *testing.T) {
	root := t.TempDir()
	a, b := filepath.Join(root, "a"), filepath.Join(root, "b")
	link(t, "b", a)
	link(t, "a", b)
	if err := writeFollowing(a, []byte("x")); !errors.Is(err, ErrLinkLoop) {
		t.Errorf("loop: err = %v", err)
	}
	self := filepath.Join(root, "self")
	link(t, "self", self)
	if err := writeFollowing(self, []byte("x")); !errors.Is(err, ErrLinkLoop) {
		t.Errorf("self loop: err = %v", err)
	}

	dir := filepath.Join(root, "adir")
	if err := os.Mkdir(dir, 0o755); err != nil { //nolint:gosec // test dir
		t.Fatal(err)
	}
	ld := filepath.Join(root, "to-dir")
	link(t, dir, ld)
	if err := writeFollowing(ld, []byte("x")); !errors.Is(err, ErrNotRegular) {
		t.Errorf("directory target: err = %v", err)
	}
	if runtime.GOOS != "windows" {
		fifo := filepath.Join(root, "fifo")
		if err := mkfifo(fifo); err != nil {
			t.Skipf("no fifo: %v", err)
		}
		lf := filepath.Join(root, "to-fifo")
		link(t, fifo, lf)
		if err := writeFollowing(lf, []byte("x")); !errors.Is(err, ErrNotRegular) {
			t.Errorf("fifo target: err = %v", err)
		}
		if fi, _ := os.Lstat(fifo); fi.Mode()&os.ModeNamedPipe == 0 {
			t.Error("the fifo was replaced")
		}
	}
	if m := leftovers(t, root); len(m) != 0 {
		t.Errorf("temp files left: %v", m)
	}
}

func TestFollowingLinksReadOnlyTargetDirLeavesTargetUnchanged(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs POSIX permissions and a non-root user")
	}
	root := t.TempDir()
	ro := filepath.Join(root, "ro")
	if err := os.Mkdir(ro, 0o755); err != nil { //nolint:gosec // test dir
		t.Fatal(err)
	}
	tgt := filepath.Join(ro, "f.yaml")
	if err := os.WriteFile(tgt, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(ro, 0o500); err != nil { //nolint:gosec // read-only directory under test
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(ro, 0o700) }) //nolint:gosec // let TempDir clean up
	l := filepath.Join(root, "config.yaml")
	link(t, tgt, l)
	if err := writeFollowing(l, []byte("new")); err == nil {
		t.Fatal("want an error from the read-only directory")
	}
	if read(t, tgt) != "old" || !isLink(t, l) {
		t.Error("target or link changed after the failure")
	}
	if fi, _ := os.Stat(ro); fi.Mode().Perm() != 0o500 {
		t.Errorf("target directory mode changed to %v", fi.Mode().Perm())
	}
}

// The target's directory is never chmod-ed, not even to 0700.
func TestFollowingLinksNeverChmodsTargetDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes")
	}
	root := t.TempDir()
	dot := filepath.Join(root, "dot")
	if err := os.Mkdir(dot, 0o755); err != nil { //nolint:gosec // test dir
		t.Fatal(err)
	}
	if err := os.Chmod(dot, 0o755); err != nil { //nolint:gosec // a shared directory
		t.Fatal(err)
	}
	l := filepath.Join(root, "config.yaml")
	link(t, filepath.Join(dot, "c.yaml"), l)
	if err := writeFollowing(l, []byte("x")); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(dot); fi.Mode().Perm() != 0o755 {
		t.Errorf("target directory mode = %v", fi.Mode().Perm())
	}
}

// The temp file lives in the target's directory (so the rename is atomic on
// its file system); the directory of the link is never written to.
func TestFollowingLinksLinkDirMayBeReadOnly(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs POSIX permissions and a non-root user")
	}
	root := t.TempDir()
	app, dot := filepath.Join(root, "app"), filepath.Join(root, "dot")
	for _, d := range []string{app, dot} {
		if err := os.Mkdir(d, 0o755); err != nil { //nolint:gosec // test dirs
			t.Fatal(err)
		}
	}
	l, tgt := filepath.Join(app, "config.yaml"), filepath.Join(dot, "c.yaml")
	link(t, tgt, l)
	if err := os.Chmod(app, 0o500); err != nil { //nolint:gosec // read-only directory under test
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(app, 0o700) }) //nolint:gosec // let TempDir clean up
	if err := writeFollowing(l, []byte("x")); err != nil {
		t.Fatal(err)
	}
	if read(t, tgt) != "x" {
		t.Error("target not written")
	}
}

package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/fsutil"
)

// dotfiles lays out an app directory whose config.yaml links into a
// "dotfiles repository" next to it.
func dotfiles(t *testing.T) (link, target string) {
	t.Helper()
	root := t.TempDir()
	app, dot := filepath.Join(root, "app"), filepath.Join(root, "dotfiles")
	for _, d := range []string{app, dot} {
		if err := os.Mkdir(d, 0o755); err != nil { //nolint:gosec // test dirs
			t.Fatal(err)
		}
	}
	target = filepath.Join(dot, "glabby.yaml")
	link = filepath.Join(app, "config.yaml")
	if err := os.Symlink(filepath.Join("..", "dotfiles", "glabby.yaml"), link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	return link, target
}

func TestSaveFollowsSymlinkToTarget(t *testing.T) {
	link, target := dotfiles(t)
	if err := os.WriteFile(target, []byte("theme: old\n"), 0o644); err != nil { //nolint:gosec // a typical dotfile mode
		t.Fatal(err)
	}
	if err := (&Config{Theme: "ocean-depths"}).Save(link); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Lstat(link)
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("config.yaml is no longer a link: %v %v", fi, err)
	}
	cfg, err := Load(target)
	if err != nil || cfg.Theme != "ocean-depths" {
		t.Fatalf("target = %+v, %v", cfg, err)
	}
	if runtime.GOOS != "windows" {
		if ti, _ := os.Stat(target); ti.Mode().Perm() != 0o600 {
			t.Errorf("target mode = %v", ti.Mode().Perm())
		}
	}
}

func TestSaveDanglingLinkCreatesTarget(t *testing.T) {
	link, target := dotfiles(t)
	if err := (&Config{Theme: "ocean-depths"}).Save(link); err != nil {
		t.Fatal(err)
	}
	if cfg, err := Load(target); err != nil || cfg.Theme != "ocean-depths" {
		t.Fatalf("target = %+v, %v", cfg, err)
	}
	// without the target directory nothing is created and the link stays
	if err := os.RemoveAll(filepath.Dir(target)); err != nil {
		t.Fatal(err)
	}
	if err := (&Config{}).Save(link); !errors.Is(err, fsutil.ErrNoTargetDir) {
		t.Fatalf("err = %v, want ErrNoTargetDir", err)
	}
	if _, err := os.Stat(filepath.Dir(target)); !errors.Is(err, os.ErrNotExist) {
		t.Error("the target directory was created")
	}
}

func TestUpdateThroughLinkKeepsLinkAndMergesChanges(t *testing.T) {
	link, target := dotfiles(t)
	var wg sync.WaitGroup
	const n = 12
	errs := make(chan error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- Update(link, func(c *Config) error {
				c.Upsert(Context{Name: fmt.Sprintf("c%02d", i), Host: "gitlab.com"})
				return nil
			})
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := Load(target)
	if err != nil || len(cfg.Contexts) != n {
		t.Fatalf("lost updates through the link: %d contexts, %v", len(cfg.Contexts), err)
	}
	if fi, _ := os.Lstat(link); fi.Mode()&os.ModeSymlink == 0 {
		t.Error("the link was replaced")
	}
}

// The lock is <path>.lock, so a writer that uses the link and one that uses
// the target path do not exclude each other: updates may be lost. What stays
// true is that every write is atomic, so the file is always valid.
func TestUpdateThroughLinkAndTargetStaysValid(t *testing.T) {
	link, target := dotfiles(t)
	var wg sync.WaitGroup
	for i := range 20 {
		path := link
		if i%2 == 1 {
			path = target
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = Update(path, func(c *Config) error {
				c.Upsert(Context{Name: fmt.Sprintf("c%02d", i), Host: "gitlab.com"})
				return nil
			})
		}()
	}
	wg.Wait()
	if _, err := Load(target); err != nil {
		t.Fatalf("config unreadable after mixed writers: %v", err)
	}
	if fi, _ := os.Lstat(link); fi.Mode()&os.ModeSymlink == 0 {
		t.Error("the link was replaced")
	}
}

func TestSaveLinkLoopAndDirTargetChangeNothing(t *testing.T) {
	root := t.TempDir()
	a, b := filepath.Join(root, "a.yaml"), filepath.Join(root, "b.yaml")
	if err := os.Symlink("b.yaml", a); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Symlink("a.yaml", b); err != nil {
		t.Fatal(err)
	}
	if err := (&Config{}).Save(a); !errors.Is(err, fsutil.ErrLinkLoop) {
		t.Errorf("loop: err = %v", err)
	}
	dir := filepath.Join(root, "d")
	if err := os.Mkdir(dir, 0o755); err != nil { //nolint:gosec // test dir
		t.Fatal(err)
	}
	l := filepath.Join(root, "to-dir.yaml")
	if err := os.Symlink("d", l); err != nil {
		t.Fatal(err)
	}
	err := Update(l, func(c *Config) error { c.Theme = "x"; return nil })
	if err == nil {
		t.Error("a directory target was accepted")
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 0 {
		t.Errorf("files appeared in the directory target: %v", ents)
	}
}

// The link is resolved once, under the lock: a link that points elsewhere by
// the time fn returns does not redirect the save away from the loaded file.
func TestUpdateSavesToTheFileItLoaded(t *testing.T) {
	link, target := dotfiles(t)
	if err := (&Config{Theme: "from-a"}).Save(target); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(filepath.Dir(target), "other.yaml")
	if err := (&Config{Theme: "from-b"}).Save(other); err != nil {
		t.Fatal(err)
	}
	err := Update(link, func(c *Config) error {
		if err := os.Remove(link); err != nil {
			return err
		}
		if err := os.Symlink(other, link); err != nil { // the swap
			return err
		}
		c.Upsert(Context{Name: "x", Host: "gitlab.com"})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	a, _ := Load(target)
	b, _ := Load(other)
	if len(a.Contexts) != 1 || a.Theme != "from-a" {
		t.Errorf("loaded file not written: %+v", a)
	}
	if len(b.Contexts) != 0 || b.Theme != "from-b" {
		t.Errorf("the swapped-in target was written: %+v", b)
	}
}

// The loaded file itself may be swapped for a link while fn runs: it is
// replaced, never followed. The target keeps ".." for the OS to resolve.
func TestUpdateNeverFollowsALinkPutOverTheTarget(t *testing.T) {
	link, target := dotfiles(t)
	if err := (&Config{Theme: "from-a"}).Save(target); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(t.TempDir(), "bashrc")
	if err := os.WriteFile(victim, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{link, target} { // through the link and directly
		err := Update(path, func(c *Config) error {
			c.Upsert(Context{Name: "x", Host: "gitlab.com"})
			if err := os.Remove(target); err != nil {
				return err
			}
			return os.Symlink(victim, target)
		})
		if err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(victim); string(b) != "keep" {
			t.Fatalf("%s: the victim was written: %q", path, b)
		}
		if fi, err := os.Lstat(target); err != nil || !fi.Mode().IsRegular() {
			t.Fatalf("%s: the target is %v, %v", path, fi, err)
		}
	}
}

func TestUpdateResolvesDotDotThroughASymlinkedDir(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory modes")
	}
	root := t.TempDir()
	holder := filepath.Join(root, "holder")
	for _, d := range []string{filepath.Join(root, "real", "deep"), holder} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	l := filepath.Join(root, "config.yaml")
	for link, to := range map[string]string{
		filepath.Join(holder, "via"): filepath.Join(root, "real", "deep"),
		l:                            "holder/via/../f.yaml",
	} {
		if err := os.Symlink(to, link); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
	}
	if err := os.Chmod(holder, 0o500); err != nil { //nolint:gosec // a directory needs the x bit
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(holder, 0o700) }) //nolint:gosec // so TempDir can be removed
	if err := Update(l, func(c *Config) error { c.Theme = "ocean-depths"; return nil }); err != nil {
		t.Fatal(err)
	}
	got, err := Load(filepath.Join(root, "real", "f.yaml"))
	if err != nil || got.Theme != "ocean-depths" {
		t.Fatalf("the target was not written: %+v, %v", got, err)
	}
}

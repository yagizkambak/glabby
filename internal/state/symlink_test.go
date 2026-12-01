package state

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// victim makes a file that a hostile symlink points to.
func victim(t *testing.T) (dir, victimPath string) {
	t.Helper()
	dir = t.TempDir()
	victimPath = filepath.Join(dir, "victim")
	if err := os.WriteFile(victimPath, []byte("precious"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, victimPath
}

// Only config.yaml follows its symlink; recent.json is replaced.
func TestRecentReplacesASymlink(t *testing.T) {
	dir, v := victim(t)
	p := filepath.Join(dir, "recent.json")
	if err := os.Symlink(v, p); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	// reading the link fails on its content, so start from a link to a valid file
	if err := os.WriteFile(v, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := (Recent{Path: p}).Add("work", "g/p"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(v); string(b) != "{}" {
		t.Errorf("the symlink target was written: %q", b)
	}
	if fi, _ := os.Lstat(p); fi.Mode()&os.ModeSymlink != 0 {
		t.Error("the symlink was kept")
	}
}

// A symlinked celebrated file counts as unreadable: nothing is written.
func TestCelebratedNeverWritesThroughASymlink(t *testing.T) {
	dir, v := victim(t)
	p := filepath.Join(dir, "celebrated.json")
	if err := os.Symlink(v, p); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	c := NewCelebrated(p)
	if c.FirstToday(time.Now()) {
		t.Error("celebrated through a symlink")
	}
	if b, _ := os.ReadFile(v); string(b) != "precious" {
		t.Errorf("the symlink target was written: %q", b)
	}
	if fi, _ := os.Lstat(p); fi.Mode()&os.ModeSymlink == 0 {
		t.Error("the symlink was replaced")
	}
}

// A link that appears after the start is replaced by the first write.
func TestCelebratedReplacesASymlinkThatAppearsLater(t *testing.T) {
	dir, v := victim(t)
	p := filepath.Join(dir, "celebrated.json")
	c := NewCelebrated(p)
	if err := os.Symlink(v, p); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if !c.FirstToday(time.Now()) {
		t.Fatal("the first celebration of a fresh file was refused")
	}
	if b, _ := os.ReadFile(v); string(b) != "precious" {
		t.Errorf("the symlink target was written: %q", b)
	}
	if fi, err := os.Lstat(p); err != nil || !fi.Mode().IsRegular() {
		t.Errorf("the symlink was kept: %v, %v", fi, err)
	}
}

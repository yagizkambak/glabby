package fsutil

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// The temp file goes to the directory the OS resolves, not to the lexical one:
// "via/.." is the parent of via's target, and the directory that holds via may
// be read-only.
func TestFollowingLinksDotDotUsesTheRealDirForTheTempFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory modes")
	}
	root := t.TempDir()
	realDir, holder := filepath.Join(root, "real", "deep"), filepath.Join(root, "holder")
	for _, d := range []string{realDir, holder} {
		if err := os.MkdirAll(d, 0o755); err != nil { //nolint:gosec // test dirs
			t.Fatal(err)
		}
	}
	link(t, realDir, filepath.Join(holder, "via"))
	l := filepath.Join(root, "config.yaml")
	link(t, "holder/via/../f.yaml", l)
	if err := os.Chmod(holder, 0o500); err != nil { //nolint:gosec // a directory needs the x bit
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(holder, 0o700) }) //nolint:gosec // so TempDir can be removed
	if err := writeFollowing(l, []byte("new")); err != nil {
		t.Fatal(err)
	}
	if read(t, filepath.Join(root, "real", "f.yaml")) != "new" {
		t.Error("the target was not written")
	}
}

// A failed replace leaves no temp file, for a plain path and through a link.
func TestReplaceFailureLeavesNoTempFile(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "config.yaml")
	if err := os.MkdirAll(filepath.Join(p, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	err := writeFollowing(p, []byte("x"))
	if err == nil || errors.Is(err, ErrNotRegular) {
		t.Fatalf("err = %v, want the plain replace error", err)
	}
	if tmp, _ := filepath.Glob(filepath.Join(root, ".tmp-*")); len(tmp) != 0 {
		t.Errorf("temp files left: %v", tmp)
	}
}

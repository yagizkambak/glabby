//go:build unix

package config

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/fsutil"
)

func TestLoadReadErrorsKeepPathAndReason(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", filepath.Join(dir, "nohome"))

	notReg := filepath.Join(dir, "sub")
	if err := os.Mkdir(notReg, 0o700); err != nil {
		t.Fatal(err)
	}
	_, err := LoadLenient(notReg)
	if want := "read config: not a regular file (" + notReg + ")"; err == nil || err.Error() != want || !errors.Is(err, fsutil.ErrNotRegular) {
		t.Fatalf("err = %v, want %q", err, want)
	}

	big := filepath.Join(dir, "big.yaml")
	if err := os.WriteFile(big, make([]byte, fsutil.MaxReadSize+1), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = LoadLenient(big)
	if want := "read config: file is too large (" + big + ")"; err == nil || err.Error() != want || !errors.Is(err, fsutil.ErrTooLarge) {
		t.Fatalf("err = %v, want %q", err, want)
	}
	if err := Update(big, func(*Config) error { return nil }); !errors.Is(err, fsutil.ErrTooLarge) {
		t.Fatalf("Update err = %v, want ErrTooLarge", err)
	}
	if st, _ := os.Stat(big); st.Size() != fsutil.MaxReadSize+1 {
		t.Fatal("the oversized file was rewritten")
	}

	exactly := filepath.Join(dir, "max.yaml")
	if err := os.WriteFile(exactly, bytes.Repeat([]byte("#"), fsutil.MaxReadSize), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadLenient(exactly); err != nil {
		t.Fatalf("a file of exactly the limit: %v", err)
	}

	huge := filepath.Join(dir, "huge.yaml")
	if err := os.WriteFile(huge, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(huge, 64<<20); err == nil {
		if _, err := LoadLenient(huge); !errors.Is(err, fsutil.ErrTooLarge) {
			t.Fatalf("sparse 64 MiB file: err = %v, want ErrTooLarge", err)
		}
	}
}

func TestLoadPermissionDeniedText(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads mode 000")
	}
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	p := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0); err != nil {
		t.Fatal(err)
	}
	_, err := LoadLenient(p)
	if want := "read config: permission denied (~/config.yaml)"; err == nil || err.Error() != want || !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("err = %v, want %q", err, want)
	}
}

func TestLoadLoopText(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", filepath.Join(dir, "nohome"))
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	if os.Symlink(b, a) != nil || os.Symlink(a, b) != nil {
		t.Skip("no symlink")
	}
	_, err := LoadLenient(a)
	if want := "read config: too many levels of symbolic links (" + a + ")"; err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
}

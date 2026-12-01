package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/app"
)

func TestDebugLoggerPermissions(t *testing.T) {
	base := t.TempDir()
	t.Setenv("XDG_STATE_HOME", base)
	log, closeLog, err := debugLogger(true)
	if err != nil {
		t.Fatalf("debugLogger: %v", err)
	}
	log.Info("hello")
	closeLog()

	dir := filepath.Join(base, app.Name)
	for path, want := range map[string]os.FileMode{
		dir:                             0o700,
		filepath.Join(dir, "debug.log"): 0o600,
	} {
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := fi.Mode().Perm(); got != want {
			t.Errorf("%s mode = %o, want %o", filepath.Base(path), got, want)
		}
	}
}

func TestDebugLoggerTightensExisting(t *testing.T) {
	base := t.TempDir()
	t.Setenv("XDG_STATE_HOME", base)
	dir := filepath.Join(base, app.Name)
	if err := os.MkdirAll(dir, 0o755); err != nil { //nolint:gosec // loose on purpose
		t.Fatal(err)
	}
	file := filepath.Join(dir, "debug.log")
	if err := os.WriteFile(file, nil, 0o644); err != nil { //nolint:gosec // loose on purpose
		t.Fatal(err)
	}
	_, closeLog, err := debugLogger(true)
	if err != nil {
		t.Fatal(err)
	}
	closeLog()
	for path, want := range map[string]os.FileMode{dir: 0o700, file: 0o600} {
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := fi.Mode().Perm(); got != want {
			t.Errorf("%s mode = %o, want %o", filepath.Base(path), got, want)
		}
	}
}

func TestDebugLoggerDisabledCreatesNothing(t *testing.T) {
	base := t.TempDir()
	t.Setenv("XDG_STATE_HOME", base)
	_, closeLog, err := debugLogger(false)
	if err != nil {
		t.Fatal(err)
	}
	closeLog()
	if entries, _ := os.ReadDir(base); len(entries) != 0 {
		t.Fatalf("disabled logger created %d entries", len(entries))
	}
}

func assertDebugLoggerRefused(t *testing.T, desc string) {
	t.Helper()
	if _, closeLog, err := debugLogger(true); err == nil {
		closeLog()
		t.Fatalf("debugLogger accepted %s", desc)
	}
}

func TestDebugLoggerRefusesSymlinkFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("O_NOFOLLOW is POSIX-only")
	}
	base := t.TempDir()
	t.Setenv("XDG_STATE_HOME", base)
	dir := filepath.Join(base, app.Name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(target, []byte("keep"), 0o644); err != nil { //nolint:gosec // loose on purpose
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, "debug.log")); err != nil {
		t.Fatal(err)
	}
	assertDebugLoggerRefused(t, "symlinked debug.log")

	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "keep" {
		t.Fatalf("target modified: %q", string(got))
	}
	fi, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o644 {
		t.Fatalf("target mode changed to %o, want 644", fi.Mode().Perm())
	}
}

func TestDebugLoggerRefusesDanglingSymlinkFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("O_NOFOLLOW is POSIX-only")
	}
	base := t.TempDir()
	t.Setenv("XDG_STATE_HOME", base)
	dir := filepath.Join(base, app.Name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "missing")
	if err := os.Symlink(target, filepath.Join(dir, "debug.log")); err != nil {
		t.Fatal(err)
	}
	assertDebugLoggerRefused(t, "dangling debug.log symlink")
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatalf("dangling target was created: %v", err)
	}
}

func TestDebugLoggerRefusesSymlinkDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require elevated privileges on Windows")
	}
	base := t.TempDir()
	t.Setenv("XDG_STATE_HOME", base)
	targetDir := filepath.Join(t.TempDir(), "victim-dir")
	if err := os.MkdirAll(targetDir, 0o755); err != nil { //nolint:gosec // loose on purpose
		t.Fatal(err)
	}
	if err := os.Symlink(targetDir, filepath.Join(base, app.Name)); err != nil {
		t.Fatal(err)
	}
	assertDebugLoggerRefused(t, "symlinked log dir")

	fi, err := os.Stat(targetDir)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o755 {
		t.Fatalf("target dir mode changed to %o, want 755", fi.Mode().Perm())
	}
	if _, err := os.Lstat(filepath.Join(targetDir, "debug.log")); !os.IsNotExist(err) {
		t.Fatalf("debug.log created inside symlinked target dir: %v", err)
	}
}

func TestDebugLoggerRefusesDanglingSymlinkDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require elevated privileges on Windows")
	}
	base := t.TempDir()
	t.Setenv("XDG_STATE_HOME", base)
	targetDir := filepath.Join(t.TempDir(), "missing-dir")
	if err := os.Symlink(targetDir, filepath.Join(base, app.Name)); err != nil {
		t.Fatal(err)
	}
	assertDebugLoggerRefused(t, "dangling symlink log dir")
	if _, err := os.Lstat(targetDir); !os.IsNotExist(err) {
		t.Fatalf("dangling dir target created: %v", err)
	}
}

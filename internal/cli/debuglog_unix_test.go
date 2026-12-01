//go:build unix

package cli

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"gitlab.com/yagizkambak/glabby/internal/app"
)

func TestDebugLoggerRefusesFIFO(t *testing.T) {
	base := t.TempDir()
	t.Setenv("XDG_STATE_HOME", base)
	dir := filepath.Join(base, app.Name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(dir, "debug.log")
	if err := unix.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, closeLog, err := debugLogger(true)
		if err == nil {
			closeLog()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("debugLogger accepted FIFO debug.log")
		}
	case <-time.After(time.Second):
		// Open the read end briefly so a blocked writer can exit on failure.
		if r, err := os.OpenFile(fifo, os.O_RDONLY|unix.O_NONBLOCK, 0); err == nil {
			_ = r.Close()
		}
		t.Fatal("debugLogger blocked on FIFO debug.log")
	}
}

func TestDebugLoggerRefusesFIFOWithReader(t *testing.T) {
	base := t.TempDir()
	t.Setenv("XDG_STATE_HOME", base)
	dir := filepath.Join(base, app.Name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(dir, "debug.log")
	if err := unix.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := os.OpenFile(fifo, os.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	assertDebugLoggerRefused(t, "FIFO debug.log with reader")
}

func TestDebugLoggerRefusesHardLink(t *testing.T) {
	base := t.TempDir()
	t.Setenv("XDG_STATE_HOME", base)
	dir := filepath.Join(base, app.Name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(base, "victim")
	if err := os.WriteFile(victim, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(victim, filepath.Join(dir, "debug.log")); err != nil {
		t.Skipf("hard links unavailable: %v", err)
	}
	assertDebugLoggerRefused(t, "hard-linked debug.log")
	if got, err := os.ReadFile(victim); err != nil || string(got) != "keep" {
		t.Fatalf("victim = %q, %v", got, err)
	}
}

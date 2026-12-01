//go:build unix

package fsutiltest

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// Deadline is how long Within waits for fn.
const Deadline = 5 * time.Second

// FIFOLink makes a FIFO and a link to it in a temp dir and returns both. The
// test is skipped where a FIFO or a link cannot be made.
func FIFOLink(t *testing.T) (fifo, link string) {
	t.Helper()
	dir := t.TempDir()
	fifo = filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("no fifo: %v", err)
	}
	link = filepath.Join(dir, "link")
	if err := os.Symlink(fifo, link); err != nil {
		t.Skipf("no symlink: %v", err)
	}
	return fifo, link
}

// Within fails the test when fn blocks; a stuck reader is released by opening
// the FIFO's other end so it does not leak into other tests.
func Within(t *testing.T, fifo string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); fn() }()
	select {
	case <-done:
	case <-time.After(Deadline):
		if f, err := os.OpenFile(fifo, os.O_RDWR, 0); err == nil {
			defer func() { _ = f.Close() }()
		}
		t.Fatal("blocked on a FIFO")
	}
}

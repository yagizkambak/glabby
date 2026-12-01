//go:build unix

package fsutil

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
)

// listenUnix returns the path of a unix socket (short path: the limit is ~100).
func listenUnix(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "fs")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	p := filepath.Join(dir, "s")
	l, err := (&net.ListenConfig{}).Listen(context.Background(), "unix", p)
	if err != nil {
		t.Skipf("no unix socket: %v", err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return p
}

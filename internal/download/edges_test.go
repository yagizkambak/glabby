package download

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestRunKeepsExistingPart(t *testing.T) {
	m, dir := newMgr(t, 1<<20)
	stale := filepath.Join(dir, "shop-api-package-7.zip.part")
	if err := os.WriteFile(stale, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := m.Run(req(bodyOf("hello", 5)))
	if err != nil || filepath.Base(p) != "shop-api-package-7-1.zip" {
		t.Fatalf("path %q err %v", p, err)
	}
	if b, _ := os.ReadFile(stale); string(b) != "old" {
		t.Fatalf("a foreign .part was touched: %q", b)
	}
}

func TestRunDirVanishesAfterStart(t *testing.T) {
	m, dir := newMgr(t, 1<<20)
	r := req(func(context.Context, int64) (io.ReadCloser, int64, error) {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
		return io.NopCloser(strings.NewReader("hello")), 5, nil
	})
	if p, err := m.Run(r); err == nil {
		t.Fatalf("saved %q into a vanished dir", p)
	}
	if _, ok := m.Progress(); ok {
		t.Fatal("still busy after a failed run")
	}
	if _, err := m.Run(req(bodyOf("x", 1))); !errors.Is(err, ErrNoDir) {
		t.Fatalf("next run err = %v, want ErrNoDir", err)
	}
}

func TestRunReadOnlyDir(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("permissions are not enforced")
	}
	m, dir := newMgr(t, 1<<20)
	if err := os.Chmod(dir, 0o500); err != nil { //nolint:gosec // a read-only directory is the point
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) }) //nolint:gosec // let TempDir clean up
	_, err := m.Run(req(bodyOf("hello", 5)))
	if err == nil || strings.Contains(err.Error(), dir) {
		t.Fatalf("err = %v, want one without the path", err)
	}
	if got := entries(t, dir); len(got) != 0 {
		t.Fatalf("left %v", got)
	}
}

func TestRunFileInPlaceOfDir(t *testing.T) {
	f := filepath.Join(t.TempDir(), "Downloads")
	if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, configured := range []bool{true, false} {
		m := New(f, configured, 1<<20)
		m.after = never
		called := false
		r := req(func(context.Context, int64) (io.ReadCloser, int64, error) {
			called = true
			return io.NopCloser(strings.NewReader("x")), 1, nil
		})
		if _, err := m.Run(r); err == nil || called {
			t.Fatalf("configured=%v: err = %v, opened = %v", configured, err, called)
		}
		if b, _ := os.ReadFile(f); string(b) != "x" {
			t.Fatal("the file in place of the dir was changed")
		}
	}
}

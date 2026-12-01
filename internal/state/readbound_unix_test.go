//go:build unix

package state

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/fsutil"
)

func TestRecentReadBound(t *testing.T) {
	dir := t.TempDir()
	pad := func(n int) []byte { return append([]byte(`{"work":["g/p"]}`), bytes.Repeat([]byte(" "), n-16)...) }

	at := filepath.Join(dir, "at.json")
	if err := os.WriteFile(at, pad(fsutil.MaxReadSize), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := (Recent{Path: at}).List("work"); err != nil || len(got) != 1 {
		t.Fatalf("a file of exactly the limit: %v, %v", got, err)
	}

	over := pad(fsutil.MaxReadSize + 1)
	overP := filepath.Join(dir, "over.json")
	huge := filepath.Join(dir, "huge.json")
	if err := os.WriteFile(overP, over, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(huge, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(huge, 64<<20); err != nil {
		t.Skipf("no sparse file: %v", err)
	}
	for _, p := range []string{overP, huge} {
		before, _ := os.Stat(p)
		r := Recent{Path: p}
		if _, err := r.List("work"); !errors.Is(err, fsutil.ErrTooLarge) {
			t.Errorf("%s: List err = %v", filepath.Base(p), err)
		}
		if err := r.Add("work", "g/q"); !errors.Is(err, fsutil.ErrTooLarge) {
			t.Errorf("%s: Add err = %v", filepath.Base(p), err)
		}
		after, _ := os.Stat(p)
		if after.Size() != before.Size() {
			t.Errorf("%s: file rewritten", filepath.Base(p))
		}
	}
	if b, _ := os.ReadFile(overP); !bytes.Equal(b, over) {
		t.Error("oversized recent.json changed")
	}
}

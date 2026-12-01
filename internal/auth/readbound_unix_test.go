//go:build unix

package auth

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/fsutil"
)

// glabYAML is a valid glab config with a token, padded with a YAML comment to
// size bytes.
func glabYAML(size int) []byte {
	head := []byte("hosts:\n  gitlab.com:\n    token: tok\n")
	return append(head, bytes.Repeat([]byte("#"), size-len(head))...)
}

func TestGlabTokenReadBound(t *testing.T) {
	dir := t.TempDir()
	atLimit := filepath.Join(dir, "at.yml")
	over := filepath.Join(dir, "over.yml")
	huge := filepath.Join(dir, "huge.yml")
	if err := os.WriteFile(atLimit, glabYAML(fsutil.MaxReadSize), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(over, glabYAML(fsutil.MaxReadSize+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(huge, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(huge, 64<<20); err != nil {
		t.Skipf("no sparse file: %v", err)
	}
	if got := (Resolver{GlabConfigPath: atLimit}).glabToken("gitlab.com", env(nil)); got != "tok" {
		t.Errorf("a file of exactly the limit: token %q", got)
	}
	for _, p := range []string{over, huge} {
		if got := (Resolver{GlabConfigPath: p}).glabToken("gitlab.com", env(nil)); got != "" {
			t.Errorf("%s: token from a file over the limit", filepath.Base(p))
		}
	}
}

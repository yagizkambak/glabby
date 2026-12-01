//go:build unix

package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/cli"
	"gitlab.com/yagizkambak/glabby/internal/config"
)

// A path chosen by the user (--config) may hold escape sequences; the text of
// the read error carries the path, and SafeErrorText must clean it.
func TestConfigReadErrorPathIsCleaned(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a\x1b]0;PWNED\x07\x1b[2Jb")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Skipf("no such directory name: %v", err)
	}
	p := filepath.Join(dir, "sub")
	if err := os.Mkdir(p, 0o700); err != nil {
		t.Fatal(err)
	}
	_, err := config.LoadLenient(p)
	if err == nil || !strings.Contains(err.Error(), "\x1b") {
		t.Fatalf("setup: err = %v", err)
	}
	got := cli.SafeErrorText(err)
	if strings.ContainsAny(got, "\x1b\x07") || !strings.HasPrefix(got, "read config: not a regular file (") {
		t.Fatalf("SafeErrorText = %q", got)
	}
	if strings.Contains(got, "PWNED") && strings.Contains(got, "\x1b") {
		t.Fatalf("escape survived: %q", got)
	}
}

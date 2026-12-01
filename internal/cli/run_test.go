package cli_test

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestRunNoContextGuidance(t *testing.T) {
	_, err := run(t, newFakeKeyring(), cfgFile(t), "")
	if err == nil || !strings.Contains(err.Error(), "config set-context") {
		t.Fatalf("err = %v, want set-context guidance", err)
	}
}

func TestRunNoTokenGuidance(t *testing.T) {
	p, kr := cfgFile(t), newFakeKeyring()
	if _, err := run(t, kr, p, "", "config", "set-context", "work", "--host", "gitlab.com"); err != nil {
		t.Fatal(err)
	}
	// run() injects only the keyring; env and glab config come from the process,
	// so isolate them.
	t.Setenv("GITLAB_TOKEN", "")
	t.Setenv("GLAB_CONFIG_DIR", filepath.Join(t.TempDir(), "missing"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(t.TempDir(), "xdg"))
	t.Setenv("HOME", t.TempDir())
	_, err := run(t, kr, p, "")
	if err == nil || !strings.Contains(err.Error(), "README.md#token") {
		t.Fatalf("err = %v, want token guidance", err)
	}
}

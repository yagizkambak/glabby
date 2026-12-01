package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/config"
)

func TestLoadContextFlagChecksRegistryHost(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.yaml")
	cfg := &config.Config{}
	cfg.Upsert(config.Context{Name: "a", Host: "gitlab.com"})
	cfg.Upsert(config.Context{Name: "b", Host: "g.corp", RegistryHost: "harbor/x"})
	if err := cfg.Save(p); err != nil {
		t.Fatal(err)
	}
	if _, err := loadContext(p, "a"); err != nil {
		t.Fatalf("good context blocked: %v", err)
	}
	_, err := loadContext(p, "b")
	if err == nil || !strings.Contains(err.Error(), "registry_host") || !strings.Contains(err.Error(), `"b"`) || strings.Contains(err.Error(), "harbor") {
		t.Fatalf("--context b: %v", err)
	}
}

func TestLoadContextBadHostOnlyBlocksTheSelectedContext(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.yaml")
	body := "current-context: a\ncontexts:\n  - name: a\n    host: gitlab.com\n  - name: b\n    host: u:pa55word@evil.example\n"
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadContext(p, ""); err != nil {
		t.Fatalf("an unused bad context stopped the start: %v", err)
	}
	for _, flag := range []string{"b"} {
		_, err := loadContext(p, flag)
		if err == nil || !strings.Contains(err.Error(), `context "b": host`) || strings.Contains(err.Error(), "pa55word") {
			t.Fatalf("--context %s: %v", flag, err)
		}
	}
	body = strings.Replace(body, "current-context: a", "current-context: b", 1)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadContext(p, ""); err == nil || !strings.Contains(err.Error(), "(invalid host)") && !strings.Contains(err.Error(), "host") {
		t.Fatalf("selected bad context must stop the start with a readable error: %v", err)
	}
	if err := os.WriteFile(p, []byte("current-context: ghost\ncontexts: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadContext(p, ""); !errors.Is(err, config.ErrDanglingContext) {
		t.Fatalf("dangling must still stop: %v", err)
	}
	if err := os.WriteFile(p, []byte("contexts: [\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadContext(p, ""); err == nil {
		t.Fatal("invalid YAML must stop the start")
	}
}

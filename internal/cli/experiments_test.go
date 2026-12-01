package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func expCfg(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestExperimentalFlagUnknownErrors(t *testing.T) {
	_, _, err := resolveExperiments([]string{"celebrate", "bogus\x1b[31m"}, expCfg(t, ""))
	if err == nil || !strings.Contains(err.Error(), "bogus") || !strings.Contains(err.Error(), "(known: celebrate)") || strings.Contains(err.Error(), "\x1b") {
		t.Fatalf("err = %v", err)
	}
}

func TestExperimentalConfigUnknownWarns(t *testing.T) {
	cfg := expCfg(t, "experimental: [' celebrate ', bogus, \"x\\x1b[2Jy\"]\n")
	on, warn, err := resolveExperiments(nil, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !on["celebrate"] || len(on) != 1 {
		t.Fatalf("on = %v", on)
	}
	if !strings.Contains(warn, "bogus") || strings.Contains(warn, "\x1b") {
		t.Fatalf("warn = %q", warn)
	}
}

func TestExperimentalNoneByDefault(t *testing.T) {
	on, warn, err := resolveExperiments(nil, expCfg(t, ""))
	if err != nil || warn != "" || len(on) != 0 {
		t.Fatalf("on=%v warn=%q err=%v", on, warn, err)
	}
}

func TestJoinToast(t *testing.T) {
	if got := joinToast("a", "", "b", "c"); got != "a; b; c" {
		t.Fatalf("got %q", got)
	}
	if got := joinToast("", "", "b"); got != "b" {
		t.Fatalf("got %q", got)
	}
}

func TestExperimentalWarnsShortlyAndCounts(t *testing.T) {
	long := strings.Repeat("x", 5000)
	_, warn, err := resolveExperiments(nil, expCfg(t, "experimental: ["+long+", b, c]\n"))
	if err != nil || len(warn) > 120 || !strings.Contains(warn, "(+2 more)") {
		t.Fatalf("len %d, %v: %.80s", len(warn), err, warn)
	}
	if _, _, err := resolveExperiments([]string{long}, expCfg(t, "")); err == nil || len(err.Error()) > 160 {
		t.Fatalf("flag error too long: %d", len(err.Error()))
	}
}

// Another context's fault must not switch the Labs features off.
func TestExperimentalReadWithABrokenContext(t *testing.T) {
	on, _, err := resolveExperiments(nil, expCfg(t, "contexts:\n- name: broken\nexperimental: [celebrate]\n"))
	if err != nil || !on["celebrate"] {
		t.Fatalf("on=%v err=%v", on, err)
	}
}

// failure-prompt was listed before it was built: an old config keeps working,
// with a warning, and the flag is refused.
func TestExperimentalRemovedName(t *testing.T) {
	on, warn, err := resolveExperiments([]string{"celebrate"}, expCfg(t, "experimental: [failure-prompt]\n"))
	if err != nil || len(on) != 1 || !on["celebrate"] || !strings.Contains(warn, "failure-prompt") {
		t.Fatalf("on=%v warn=%q err=%v", on, warn, err)
	}
	if _, _, err := resolveExperiments([]string{"failure-prompt"}, expCfg(t, "")); err == nil {
		t.Fatal("the flag accepts failure-prompt")
	}
}

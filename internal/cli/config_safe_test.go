package cli_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"gitlab.com/yagizkambak/glabby/internal/cli"
	"gitlab.com/yagizkambak/glabby/internal/config"
)

// hostileNames are values a hostile config.yaml or a pasted argument may hold.
var hostileNames = map[string]struct{ in, want string }{
	"osc title":     {"a\x1b]0;x\x07b", "a\ufffdb"},
	"csi clear":     {"a\x1b[2Jb", "a\ufffdb"},
	"c1 csi":        {"a\u009b2Jb", "a\ufffdb"},
	"cr":            {"a\rb", "a b"},
	"newline":       {"a\nb", "a b"},
	"tab":           {"a\tb", "a b"},
	"bidi override": {"a\u202eb", "a\ufffdb"},
	"zero width":    {"a\u200bb", "a\ufffdb"},
	"joiner":        {"a\u200db", "a\ufffdb"},
	"invalid utf8":  {"a\xff\xfeb", "a\ufffd\ufffdb"},
}

// runBoth runs the CLI and returns stdout, stderr and the error text.
func runBoth(t *testing.T, kr *fakeKeyring, cfgPath string, args ...string) (stdout, stderr, errText string) {
	t.Helper()
	var out, errb bytes.Buffer
	cmd := cli.NewRoot(cli.Streams{In: strings.NewReader(""), Out: &out, Err: &errb}, cli.WithKeyring(kr))
	cmd.SetArgs(append([]string{"--config", cfgPath}, args...))
	if err := cmd.Execute(); err != nil {
		errText = err.Error()
	}
	return out.String(), errb.String(), errText
}

// assertPlain fails when text carries a control byte (other than the newline
// that ends a line), a bidi control, a C1 character or invalid UTF-8.
func assertPlain(t *testing.T, what, text string) {
	t.Helper()
	if !utf8.ValidString(text) {
		t.Errorf("%s: invalid UTF-8 in %q", what, text)
	}
	for _, r := range text {
		bad := r < 0x20 && r != '\n' || r == 0x7f || r >= 0x80 && r < 0xa0 || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069
		if bad {
			t.Errorf("%s: control character U+%04X in %q", what, r, text)
			return
		}
	}
}

func hostileConfig(t *testing.T, name string) string {
	t.Helper()
	p := cfgFile(t)
	cfg := &config.Config{
		CurrentContext: name,
		Contexts: []config.Context{
			{Name: name, Host: "gitlab.com", Project: "grp/" + name},
			{Name: "ok", Host: "gitlab.com", Project: "g/p"},
		},
	}
	if err := cfg.Save(p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestConfigCommandsPrintHostileNamesSafely(t *testing.T) {
	for label, h := range hostileNames {
		hostile := h.in
		t.Run(label, func(t *testing.T) {
			p := hostileConfig(t, hostile)
			kr := newFakeKeyring()

			out, errOut, errText := runBoth(t, kr, p, "config", "get-contexts")
			assertPlain(t, "get-contexts stdout", out)
			assertPlain(t, "get-contexts stderr", errOut)
			assertPlain(t, "get-contexts error", errText)
			// header + two contexts: a hostile tab or newline must not add a column or row
			rows := strings.Split(strings.TrimRight(out, "\n"), "\n")
			if len(rows) != 3 {
				t.Errorf("get-contexts has %d rows, want 3:\n%q", len(rows), out)
			}

			if !strings.Contains(out, "*        "+h.want+" ") || !strings.Contains(out, "grp/"+h.want+"\n") {
				t.Errorf("get-contexts does not show %q:\n%q", h.want, out)
			}

			out, errOut, errText = runBoth(t, kr, p, "config", "current-context")
			if out != h.want+"\n" {
				t.Errorf("current-context = %q, want %q", out, h.want+"\n")
			}
			assertPlain(t, "current-context stdout", out)
			assertPlain(t, "current-context stderr", errOut)
			assertPlain(t, "current-context error", errText)

			for _, args := range [][]string{
				{"config", "use-context", hostile},
				{"config", "set-context", hostile, "--host", "gitlab.com"},
				{"config", "set-token", hostile},
				{"config", "delete-context", hostile},
				{"config", "set-theme", hostile},
			} {
				out, errOut, errText = runBoth(t, kr, p, args...)
				assertPlain(t, args[1]+" stdout", out)
				assertPlain(t, args[1]+" stderr", errOut)
				assertPlain(t, args[1]+" error", errText)
			}
		})
	}
}

// The warning line names the config file: a hostile --config path must not
// reach the terminal raw.
func TestConfigWarningWithHostilePathIsSafe(t *testing.T) {
	p := filepath.Join(t.TempDir(), "c\x1b]0;PWNED\x07\x1b[2J.yaml")
	dup := "contexts:\n  - {name: a, host: gitlab.com}\n  - {name: a, host: gitlab.com}\n"
	if err := os.WriteFile(p, []byte(dup), 0o600); err != nil {
		t.Skipf("file name not supported: %v", err)
	}
	_, errOut, _ := runBoth(t, newFakeKeyring(), p, "config", "get-contexts")
	if !strings.Contains(errOut, "warning: invalid config") {
		t.Fatalf("no warning: %q", errOut)
	}
	assertPlain(t, "warning", errOut)
}

//go:build linux

package e2e

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

const testProject = "acme/shop/shop-api"

// world is one isolated machine: its own home, config, state and download
// directories under a temporary directory, and a fake GitLab to talk to.
type world struct {
	t        *testing.T
	gl       *fake
	home     string
	cfgDir   string // $XDG_CONFIG_HOME/glabby
	stateDir string // $XDG_STATE_HOME/glabby
	dlDir    string
	work     string // the working directory of the process
	extraEnv []string
	tel      string // "off" (default), "on", or "" for not asked yet
}

// newWorld makes the directories and a config with one context for gl.
func newWorld(t *testing.T, gl *fake) *world {
	t.Helper()
	home := t.TempDir()
	w := &world{
		t: t, gl: gl, home: home,
		cfgDir:   filepath.Join(home, "c", "glabby"),
		stateDir: filepath.Join(home, "s", "glabby"),
		dlDir:    filepath.Join(home, "dl"),
		work:     filepath.Join(home, "work"),
		tel:      "off",
	}
	for _, d := range []string{w.cfgDir, w.stateDir, w.dlDir, w.work} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	w.writeConfig(w.config(testProject, ""))
	return w
}

// config renders a config with one context for the fake; extra is appended.
func (w *world) config(project, extra string) string {
	proj := ""
	if project != "" {
		proj = "    project: " + project + "\n"
	}
	tel := ""
	if w.tel != "" {
		tel = fmt.Sprintf("telemetry: %q\ntelemetry_chosen: \"2026-01-01\"\n", w.tel)
	}
	return fmt.Sprintf("current-context: e2e\ncontexts:\n  - name: e2e\n    host: %s\n%s%sdownload_dir: %s\n%s",
		w.gl.addr(), proj, tel, w.dlDir, extra)
}

func (w *world) writeConfig(s string) {
	w.t.Helper()
	if err := os.WriteFile(filepath.Join(w.cfgDir, "config.yaml"), []byte(s), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

// env is the whole environment of the process: nothing is inherited, every
// directory is the temporary one, there is no session bus, no proxy, and the
// only trusted CA is the test one.
func (w *world) env() []string {
	e := []string{
		"HOME=" + w.home,
		"XDG_CONFIG_HOME=" + filepath.Join(w.home, "c"),
		"XDG_STATE_HOME=" + filepath.Join(w.home, "s"),
		"XDG_DATA_HOME=" + filepath.Join(w.home, "d"),
		"XDG_CACHE_HOME=" + filepath.Join(w.home, "k"),
		"DBUS_SESSION_BUS_ADDRESS=disabled:",
		"TERM=xterm-256color",
		"LANG=C.UTF-8",
		"PATH=/usr/bin:/bin",
		"SSL_CERT_FILE=" + caFile,
		"GITLAB_TOKEN=" + leakProbe,
		"GITLAB_HOST=" + w.gl.addr(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
	}
	return append(e, w.extraEnv...)
}

// start runs glabby in the working directory with the given flags.
func (w *world) start(args ...string) *session {
	w.t.Helper()
	return startSession(w.t, w.env(), w.work, args...)
}

// run runs glabby without a terminal (a subcommand) and returns its output.
func (w *world) run(args ...string) (string, error) { return runPlain(w.env(), w.work, args...) }

// listFiles lists the paths of the files under root, without following
// symbolic links; a directory for which skip is true is left out.
func listFiles(root string, skip func(string) bool) []string {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		p := filepath.Join(root, e.Name())
		switch {
		case e.IsDir() && skip != nil && skip(p):
		case e.IsDir():
			out = append(out, listFiles(p, skip)...)
		default:
			out = append(out, p)
		}
	}
	return out
}

// tokenLeaks lists the files under the home directory that hold the token. The
// token comes through the environment, so no file may.
func (w *world) tokenLeaks() []string {
	var bad []string
	for _, p := range listFiles(w.home, nil) {
		if b, err := os.ReadFile(p); err == nil && strings.Contains(string(b), leakProbePart) {
			bad = append(bad, p)
		}
	}
	return bad
}

// mustNotLeak fails the test when the token is in any file of the home.
func (w *world) mustNotLeak() {
	w.t.Helper()
	if bad := w.tokenLeaks(); len(bad) > 0 {
		w.t.Fatalf("token found in files: %v", bad)
	}
}

// dropPartialTail cuts what the read of the pty may have split: an escape
// sequence or a character whose last bytes have not arrived yet.
func dropPartialTail(raw []byte) []byte {
	if i := bytes.LastIndexByte(raw, 0x1b); i >= 0 && partialEscape(raw[i+1:]) {
		raw = raw[:i]
	}
	for n := 1; n < 4 && n <= len(raw); n++ {
		if c := raw[len(raw)-n]; c >= 0xc0 { // a lead byte: is the character whole?
			if !utf8.FullRune(raw[len(raw)-n:]) {
				return raw[:len(raw)-n]
			}
			break
		}
	}
	return raw
}

// maxPartial is the longest string sequence that is waited for.
const maxPartial = 4096

// partialEscape says rest, what follows an ESC at the end of the output, does
// not hold the whole sequence yet.
func partialEscape(rest []byte) bool {
	if len(rest) == 0 {
		return true
	}
	switch rest[0] {
	case '[':
		return !bytes.ContainsFunc(rest[1:], func(r rune) bool { return r >= 0x40 && r <= 0x7e })
	case ']':
		return len(rest) < maxPartial && !bytes.Contains(rest, []byte{7}) && !bytes.Contains(rest, []byte("\x1b\\"))
	case 'P', 'X', '^', '_':
		return len(rest) < maxPartial && !bytes.Contains(rest, []byte("\x1b\\"))
	}
	for _, c := range rest { // intermediates, then the final byte
		if c < 0x20 || c > 0x2f {
			return false
		}
	}
	return true
}

// cleanScreen fails the test when the raw output holds anything forbidden.
func cleanScreen(t *testing.T, s *session, bellOK bool) {
	t.Helper()
	raw := s.rawOut()
	if !s.exited() { // a process that has ended leaves nothing half read
		raw = dropPartialTail(raw)
	}
	if bad := checkRaw(raw, bellOK); len(bad) > 0 {
		if len(bad) > 8 {
			bad = bad[:8]
		}
		t.Fatalf("forbidden output:\n  %s", strings.Join(bad, "\n  "))
	}
	if strings.Contains(string(s.rawOut()), leakProbePart) {
		t.Fatal("the token is on the screen")
	}
	if f := s.foreignConns(); len(f) > 0 {
		t.Fatalf("the app connected to an address that is not the fake: %v", f)
	}
}

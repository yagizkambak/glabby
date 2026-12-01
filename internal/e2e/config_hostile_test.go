//go:build linux

package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// settle says the app either ended with an error message or still answers a
// key. It fails the test when it does neither within 10 s.
func settle(t *testing.T, s *session) (ended bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if exited, err := s.waitExit(100 * time.Millisecond); exited {
			if err == nil || !strings.Contains(s.text(), "error: ") {
				t.Fatalf("the app ended without a failure and a message (err %v):\n%s", err, tail(s.text(), 400))
			}
			return true
		}
		if strings.Contains(s.text(), "glabby") && s.answersKeys(2*time.Second) {
			return false
		}
	}
	t.Fatalf("neither ended nor answers keys; screen:\n%s", tail(s.text(), 600))
	return false
}

// bomb is a billion-laughs document: nine levels of nine aliases.
func bomb() string {
	var b strings.Builder
	b.WriteString("x-bomb:\n  a: &a0 [lol, lol, lol, lol, lol, lol, lol, lol, lol]\n")
	for i := 1; i < 9; i++ {
		refs := strings.TrimSuffix(strings.Repeat(fmt.Sprintf("*a%d, ", i-1), 9), ", ")
		fmt.Fprintf(&b, "  a%d: &a%d [%s]\n", i, i, refs)
	}
	return b.String()
}

const hostileName = `"\e]52;c;eA==\a\e]0;pwn\aCNRYctx\e[2J\e_apc\e\\\u202e\u009b31m"`

// manyContexts is n valid-looking contexts.
func manyContexts(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "  - {name: c%d, host: h%d.example, project: g/p%d}\n", i, i, i)
	}
	return b.String()
}

// TestHostileConfigFile feeds broken, huge and hostile config files. The app
// ends with a clean message or runs; it never hangs, never grows beyond the
// bound and never prints a forbidden sequence.
func TestHostileConfigFile(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		cfg  func(w *world) string
	}{
		{"alias bomb", func(w *world) string { return w.config(testProject, bomb()) }},
		{"alias bomb alone", func(*world) string { return bomb() }},
		{"not yaml", func(*world) string { return "\x00\x01\x02 garbage: [unclosed\n\t\"" }},
		{"binary", func(*world) string { return strings.Repeat("\xff\xfe\x00", 1000) }},
		{"contexts is a string", func(*world) string { return "current-context: a\ncontexts: nope\n" }},
		{"null contexts", func(*world) string { return "current-context: a\ncontexts: [null, ~, {}]\n" }},
		{"dangling current", func(*world) string { return "current-context: " + hostileName + "\ncontexts: []\n" }},
		{"duplicate contexts", func(w *world) string {
			return "current-context: e2e\ncontexts:\n  - {name: e2e, host: " + w.gl.addr() + "}\n  - {name: e2e, host: other.example}\n"
		}},
		{"escapes in the current name", func(*world) string {
			return "current-context: " + hostileName + "\ncontexts:\n  - {name: " + hostileName + ", host: " + hostileName + ", project: " + hostileName + "}\n"
		}},
		{"32 MiB of comments", func(w *world) string {
			return w.config(testProject, strings.Repeat("# "+strings.Repeat("c", 62)+"\n", 32<<14))
		}},
		{"100000 contexts", func(w *world) string {
			return strings.Replace(w.config(testProject, ""), "contexts:\n", "contexts:\n"+manyContexts(100000), 1)
		}},
		{"deep flow nesting", func(w *world) string { return w.config(testProject, "x: "+strings.Repeat("[", 100000)+"\n") }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, newFake(t, true, nil))
			w.writeConfig(c.cfg(w))
			s := w.start()
			ended := settle(t, s)
			cleanScreen(t, s, false)
			if !ended {
				s.quit()
			}
			w.mustNotLeak()
			checkPeak(t, s)
		})
	}
}

// TestHostileContextNamesAreCleanedInTheList shows the context list of a
// config whose second context is made of escape sequences.
func TestHostileContextNamesAreCleanedInTheList(t *testing.T) {
	t.Parallel()
	w := newWorld(t, newFake(t, true, nil))
	w.writeConfig(w.config(testProject, "")[:0] + fmt.Sprintf(
		"current-context: e2e\ncontexts:\n  - {name: e2e, host: %s, project: %s}\n  - {name: %s, host: \"x.example\", project: %s}\n"+
			"telemetry: \"off\"\ntelemetry_chosen: \"2026-01-01\"\ndownload_dir: %s\n",
		w.gl.addr(), testProject, hostileName, hostileName, w.dlDir))
	s := w.start()
	s.mustSee("shop-api", 8*time.Second)
	s.drive([]string{":ctx"})
	s.mustSee("CNRYctx", 4*time.Second)
	cleanScreen(t, s, false)
	s.quit()
}

// nearCap is the config with as many contexts of the given line shape as fit
// just under the 1 MiB the app reads.
func nearCap(w *world, line string) string {
	base := w.config(testProject, "")
	var b strings.Builder
	for i := 0; len(base)+b.Len()+len(line)+8 < fsutilCap-512; i++ {
		fmt.Fprintf(&b, line, i)
	}
	return strings.Replace(base, "contexts:\n", "contexts:\n"+b.String(), 1)
}

// TestConfigJustUnderTheCapIsRead fills the config to just under the cap with
// contexts. The current one comes last, so the project on the screen proves
// the whole file was parsed; the app stays under the bound and ctrl+c ends it.
func TestConfigJustUnderTheCapIsRead(t *testing.T) {
	t.Parallel()
	w := newWorld(t, newFake(t, true, nil))
	cfg := nearCap(w, "  - {name: c%d, host: h, project: p}\n")
	if n := strings.Count(cfg, "name: c"); n < 20000 || len(cfg) >= fsutilCap {
		t.Fatalf("%d contexts in %d bytes: not a case just under the cap", n, len(cfg))
	}
	w.writeConfig(cfg)
	s := w.start()
	s.mustSee("shop-api", 8*time.Second)
	s.drive([]string{":ctx"})
	s.mustSee("c0", 6*time.Second)
	if !s.answersKeys(3 * time.Second) {
		t.Fatal("no answer to a key")
	}
	cleanScreen(t, s, false)
	s.quit()
	checkPeak(t, s)
	w.mustNotLeak()
}

// fsutilCap is the size the app reads of a config or state file: 1 MiB.
const fsutilCap = 1 << 20

// TestHostileRecentProjects writes a recent.json of escape sequences, one that
// is huge and ones of the wrong shape.
func TestHostileRecentProjects(t *testing.T) {
	t.Parallel()
	huge := `{"e2e":[` + strings.Repeat(`"g/p",`, 2_000_000) + `"g/last"]}`
	// 170000 entries fill the file to just under the cap
	near := `{"e2e":["g/CNRYfirst",` + strings.Repeat(`"g/p",`, (fsutilCap-64)/6-1) + `"g/last"]}`
	cases := []struct{ name, body, want string }{
		{"escapes", `{"e2e":["\u001b]52;c;eA==\u0007CNRYrecent\u001b[2J","\u009b31mx/y"]}`, "CNRYrecent"},
		{"huge list", huge, ""},
		{"170000 entries under the cap", near, "CNRYfirst"},
		{"wrong types", `{"e2e":"x","other":[1,null,{"a":[]}]}`, ""},
		{"invalid", "{\"e2e\":[\x00\xff", ""},
		{"deep", strings.Repeat("[", 1<<20), ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			checkRecent(t, c.body, c.want)
		})
	}
}

func checkRecent(t *testing.T, body, want string) {
	t.Helper()
	w := newWorld(t, newFake(t, true, nil))
	if err := os.WriteFile(filepath.Join(w.stateDir, "recent.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	s := w.start()
	s.mustSee("shop-api", 8*time.Second)
	s.drive([]string{":proj"})
	// The picker is drawn with the answer of the server; drawing 170000 recent
	// entries beside the other parallel tests takes longer than a usual screen.
	s.mustSee("alice", waitDefault)
	if want != "" {
		s.mustSee(want, 4*time.Second)
	}
	if !s.answersKeys(3 * time.Second) {
		t.Fatal("no answer to a key")
	}
	cleanScreen(t, s, false)
	// ctrl+c ends a picker of 170000 entries at once here, but a CI runner with
	// -race needed over 5 s once; a hang still fails.
	s.send("\x03")
	if ok, _ := s.waitExit(4 * quitWithin); !ok {
		t.Fatal("the process did not exit after ctrl+c")
	}
	checkPeak(t, s)
}

// checkPeak fails when the process grew beyond the bound.
func checkPeak(t *testing.T, s *session) {
	t.Helper()
	if peak := s.peakRSSKiB(); peak > peakRSSLimitKiB {
		t.Fatalf("peak RSS %d KiB is over %d KiB", peak, peakRSSLimitKiB)
	}
}

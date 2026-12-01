//go:build linux

package e2e

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"
)

// terminalRestored reports that the alternate screen was left and the cursor
// shown again after the last time they were taken.
func terminalRestored(raw []byte) bool {
	last := func(seq string) int { return bytes.LastIndex(raw, []byte(seq)) }
	return last("\x1b[?1049h") < last("\x1b[?1049l") && last("\x1b[?25l") < last("\x1b[?25h")
}

// waitCount waits until the fake saw a request of the route.
func waitCount(t *testing.T, gl *fake, route string) {
	t.Helper()
	deadline := time.Now().Add(waitDefault)
	for gl.count(route) == 0 && time.Now().Before(deadline) {
		time.Sleep(pollEvery)
	}
	if gl.count(route) == 0 {
		t.Fatalf("the app never asked for %s; asked for %v", route, routesOf(gl))
	}
}

// hang never answers the route until the client gives up.
func hang(route string) responder {
	return answerOn(route, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
}

// TestExitPathsRestoreTheTerminal ends the app every way while a request hangs.
// It must end within 5 s, leave the alternate screen, show the cursor, and
// leave the token nowhere on disk.
func TestExitPathsRestoreTheTerminal(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		hang string
		end  func(s *session)
	}{
		{"ctrl+c", "", func(s *session) { s.send("\x03") }},
		{":q", "", func(s *session) { s.command("q") }},
		{":quit", "", func(s *session) { s.command("quit") }},
		{"ctrl+c while loading", "gql:pipelines", func(s *session) { s.send("\x03") }},
		{"SIGTERM while loading", "gql:pipelines", func(s *session) { s.signal(syscall.SIGTERM) }},
		{"SIGINT while loading", "gql:pipelines", func(s *session) { s.signal(syscall.SIGINT) }},
		{"SIGHUP while loading", "gql:pipelines", func(s *session) { s.signal(syscall.SIGHUP) }},
		{"SIGTERM in the palette", "", func(s *session) { s.send(":"); s.signal(syscall.SIGTERM) }},
		{"SIGTERM with a hanging trace", "trace", func(s *session) { s.signal(syscall.SIGTERM) }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			checkExit(t, c.hang, c.end)
		})
	}
}

// checkExit starts the app with the route hang hanging (none when empty), ends
// it with end once that request is under way, and checks the terminal.
func checkExit(t *testing.T, hung string, end func(s *session)) {
	t.Helper()
	var script responder
	if hung != "" {
		script = hang(hung)
	}
	gl := newFake(t, true, script)
	w := newWorld(t, gl)
	s := w.start()
	s.mustSee("glabby", 8*time.Second)
	if hung == "trace" {
		s.drive([]string{"?#1428", "\r", "?compile", "\r"})
	}
	if hung != "" {
		waitCount(t, gl, hung) // the request that hangs is under way
	} else {
		s.mustSee("#1428", 6*time.Second)
	}
	end(s)
	if exited, _ := s.waitExit(5 * time.Second); !exited {
		t.Fatal("the process did not end")
	}
	if !terminalRestored(s.rawOut()) {
		t.Fatalf("terminal not restored; tail %q", tail(string(s.rawOut()), 200))
	}
	cleanScreen(t, s, false)
	w.mustNotLeak()
}

// TestSIGTERMDuringStartupCheck ends the app while the first request hangs,
// before any screen exists.
func TestSIGTERMDuringStartupCheck(t *testing.T) {
	t.Parallel()
	gl := newFake(t, true, hang("scopes"))
	w := newWorld(t, gl)
	s := w.start()
	waitCount(t, gl, "scopes")
	s.signal(syscall.SIGTERM)
	if exited, _ := s.waitExit(5 * time.Second); !exited {
		t.Fatal("the process did not end")
	}
	if bytes.Contains(s.rawOut(), []byte("\x1b[?1049h")) && !terminalRestored(s.rawOut()) {
		t.Fatal("the alternate screen was entered and not left")
	}
	w.mustNotLeak()
}

var jsonControl = regexp.MustCompile(`\\u00(1b|9[0-9a-f])|\\u202e|\\u2066`)

// TestDebugLogHoldsNoTokenAndNoEscapes runs with --debug while the server
// answers the start-up check with hostile bytes and the git remote is hostile,
// then reads debug.log. The entries of those failures must be there, cleaned.
func TestDebugLogHoldsNoTokenAndNoEscapes(t *testing.T) {
	t.Parallel()
	h := jsonString(hostileString("dbg"))
	cases := []struct {
		name   string
		script responder
		msg    string // the entry that proves the failure was logged
		canary bool   // the server's text is in the entry, cleaned
		remote string // a hostile origin in a repository, with no project configured
	}{
		{"status line and header", rawStatus("scopes", "dbg"), "token scopes unavailable", false, ""},
		{"500 message", failWith("scopes", 500, `{"message":`+h+`}`), "token scopes unavailable", true, ""},
		{"403 error", failWith("scopes", 403, `{"error":`+h+`}`), "token scopes unavailable", true, ""},
		{"hostile remote", nil, "no project detected", false, "https://HOST/\x1b]52;c;ZXZpbA==\x07CNRYdbg\x1b[2J\u009b31m/x"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, newFake(t, true, c.script))
			if c.remote != "" {
				w.writeConfig(w.config("", ""))
				gitRepo(t, w, originURL(strings.ReplaceAll(c.remote, "HOST", w.gl.addr())))
			}
			s := w.start("--debug")
			s.mustSee("glabby", 8*time.Second)
			ready := "#1428"
			if c.remote != "" {
				ready = "alice" // no project: the picker
			}
			s.mustSee(ready, 8*time.Second) // the app is up: the prepare step ran and logged
			cleanScreen(t, s, false)
			s.quit()
			checkDebugLog(t, w, c.msg, c.canary)
			w.mustNotLeak()
		})
	}
}

// checkDebugLog reads debug.log of w: the entry msg is there, and nothing in
// the file is a control byte, an escaped control or the token.
func checkDebugLog(t *testing.T, w *world, msg string, canary bool) {
	t.Helper()
	path := filepath.Join(w.stateDir, "debug.log")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("no debug log: %v", err)
	}
	if !strings.Contains(string(b), msg) {
		t.Fatalf("the debug log has no %q entry:\n%s", msg, b)
	}
	if canary && !strings.Contains(string(b), canaryText) {
		t.Fatalf("the server text is not in the log, so the test proves nothing:\n%s", b)
	}
	if bytes.Contains(b, []byte(leakProbePart)) {
		t.Fatal("the token is in the debug log")
	}
	for _, c := range b {
		if c == 0x1b || c == 0x7f || c < 0x20 && c != '\n' || c == 0xc2 {
			t.Fatalf("raw control byte %#x in the debug log", c)
		}
	}
	if m := jsonControl.Find(b); m != nil || strings.Contains(string(b), "ZXZpbA") {
		t.Fatalf("an escape sequence reached the debug log: %q", m)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm()&0o077 != 0 {
		t.Fatalf("the debug log is readable by others: %v", fi.Mode())
	}
}

const canaryText = "CNRYdbg"

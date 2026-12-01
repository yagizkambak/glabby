package cli

import (
	"bytes"
	"log"
	"log/slog"
	"strings"
	"sync"
	"testing"
)

type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// net/http writes "Unsolicited response received on idle HTTP channel" with the
// standard logger, which defaults to stderr and would draw over the alt
// screen. runTUI's slog.SetDefault redirects that logger into the slog
// handler (Go 1.21+); this test pins it, in debug and non-debug mode.
func TestStdLoggerDoesNotReachStderrUnderTUI(t *testing.T) {
	for _, debug := range []bool{false, true} {
		name := "no debug"
		if debug {
			name = "debug"
		}
		t.Run(name, func(t *testing.T) {
			t.Setenv("XDG_STATE_HOME", t.TempDir())
			prevSlog, prevOut, prevFlags := slog.Default(), log.Writer(), log.Flags()
			t.Cleanup(func() {
				slog.SetDefault(prevSlog)
				log.SetOutput(prevOut)
				log.SetFlags(prevFlags)
			})
			stderr := &lockedBuf{}
			log.SetOutput(stderr) // stands for os.Stderr, the std logger's default
			log.Print("before: reaches stderr")
			if !strings.Contains(stderr.String(), "before") {
				t.Fatal("test setup: the std logger does not write to the stand-in")
			}
			stderr.b.Reset()

			_, closeLog, err := startLogging(debug) // as runTUI does
			if err != nil {
				t.Fatal(err)
			}
			defer closeLog()

			log.Print("Unsolicited response received on idle HTTP channel")
			log.Printf("second %d", 2)
			if got := stderr.String(); got != "" {
				t.Fatalf("std logger reached stderr: %q", got)
			}
		})
	}
}

//go:build linux

package e2e

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

const (
	termCols = 118
	termRows = 30
	// pollEvery is how often the waits look at the output.
	pollEvery = 20 * time.Millisecond
	// waitDefault is the deadline of every wait that does not name its own.
	waitDefault = 10 * time.Second
	// quitWithin is how long ctrl+c may take to end the app.
	quitWithin = 5 * time.Second
)

// Terminal queries Bubble Tea sends at start; an unanswered one costs 5 s.
var queryReplies = []struct{ query, reply string }{
	{"\x1b]11;?", "\x1b]11;rgb:0000/0000/0000\x1b\\"},
	{"\x1b[6n", "\x1b[1;1R"},
}

// openPty opens a master and slave pair of a new pseudo terminal.
func openPty() (master, slave *os.File, err error) {
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	master = os.NewFile(uintptr(fd), "/dev/ptmx")
	n, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err == nil {
		err = unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0)
	}
	if err == nil {
		err = unix.IoctlSetWinsize(fd, unix.TIOCSWINSZ, &unix.Winsize{Row: termRows, Col: termCols})
	}
	if err != nil {
		_ = master.Close()
		return nil, nil, err
	}
	slave, err = os.OpenFile("/dev/pts/"+strconv.Itoa(n), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		_ = master.Close()
		return nil, nil, err
	}
	return master, slave, nil
}

// session is one glabby process on a pseudo terminal.
type session struct {
	t      *testing.T
	cmd    *exec.Cmd
	master *os.File
	done   chan struct{}
	reaped chan struct{} // closed when the process was waited for: its pid may be reused from then on

	mu       sync.Mutex
	raw      []byte
	replied  map[string]int
	queries  map[string]int // the queries seen, by text
	queryOff map[string]int // where the search for each goes on
	exitErr  error
	peakKiB  int // highest VmHWM seen by the sampler
	lastKey  string
	plain    strings.Builder // text() so far
	plainOff int             // the bytes of raw that plain was made from
	foreign  []string
}

// startSession runs bin with args and env on a new pty. The process is killed
// at cleanup when it is still alive.
func startSession(t *testing.T, env []string, dir string, args ...string) *session {
	t.Helper()
	master, slave, err := openPty()
	if err != nil {
		t.Fatalf("no pty available: %v", err)
	}
	cmd := command(env, dir, args)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	_ = slave.Close()
	s := &session{t: t, cmd: cmd, master: master, done: make(chan struct{}), reaped: make(chan struct{}), replied: map[string]int{}, queries: map[string]int{}, queryOff: map[string]int{}}
	pumped := make(chan struct{})
	go func() { s.pump(); close(pumped) }()
	go s.sample()
	go s.watchNet()
	go func() {
		err := cmd.Wait()
		close(s.reaped)
		select { // the last output may still be in the pipe
		case <-pumped:
		case <-time.After(time.Second):
		}
		s.mu.Lock()
		s.exitErr = err
		s.mu.Unlock()
		close(s.done)
	}()
	t.Cleanup(s.close)
	return s
}

// pump copies the terminal output into raw and answers the start-up queries.
func (s *session) pump() {
	buf := make([]byte, 32<<10)
	for {
		n, err := s.master.Read(buf)
		if n > 0 {
			s.mu.Lock()
			s.raw = append(s.raw, buf[:n]...)
			s.answerLocked()
			s.mu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

// answerLocked replies to every query seen so far that has no reply yet. Only
// the output since the last look is searched, from where a query that was split
// between two reads would have begun; a whole query never fits in that overlap.
func (s *session) answerLocked() {
	for _, q := range queryReplies {
		off := s.queryOff[q.query]
		s.queries[q.query] += bytes.Count(s.raw[off:], []byte(q.query))
		s.queryOff[q.query] = max(len(s.raw)-(len(q.query)-1), off)
		for ; s.replied[q.query] < s.queries[q.query]; s.replied[q.query]++ {
			_, _ = s.master.WriteString(q.reply)
		}
	}
}

// close kills the process when it still runs and releases the terminal.
func (s *session) close() {
	select {
	case <-s.done:
	default:
		_ = s.cmd.Process.Kill()
		<-s.done
	}
	_ = s.master.Close()
}

// send types keys, one write each so that Bubble Tea sees them as keys and not
// as a paste.
func (s *session) send(keys ...string) {
	s.t.Helper()
	for _, k := range keys {
		if s.lastKey == "\x1b" {
			// A key that follows a bare escape in the same read is parsed as
			// alt+key, so let the app finish with the escape first.
			s.waitQuiet(100*time.Millisecond, 3*time.Second)
		}
		if _, err := s.master.WriteString(k); err != nil && !s.exited() {
			s.t.Fatalf("send %q: %v", k, err)
		}
		s.lastKey = k
		time.Sleep(30 * time.Millisecond)
	}
}

// waitQuiet waits until the process wrote nothing for quiet, at most limit.
func (s *session) waitQuiet(quiet, limit time.Duration) {
	deadline := time.Now().Add(limit)
	last, since := s.rawLen(), time.Now()
	for time.Now().Before(deadline) && !s.exited() {
		time.Sleep(pollEvery)
		if n := s.rawLen(); n != last {
			last, since = n, time.Now()
		} else if time.Since(since) >= quiet {
			return
		}
	}
}

func (s *session) exited() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

// rawOut is everything the process wrote so far.
func (s *session) rawOut() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return bytes.Clone(s.raw)
}

// rawLen is the number of bytes written so far.
func (s *session) rawLen() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.raw)
}

// rawFrom is the output after offset mark.
func (s *session) rawFrom(mark int) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	if mark > len(s.raw) {
		return nil
	}
	return bytes.Clone(s.raw[mark:])
}

// text is the output with control sequences removed. It is built once, as the
// output grows: the waits poll it every 20 ms, and reading the whole output
// again each time costs more than the app does.
func (s *session) text() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if chunk := dropPartialTail(s.raw[s.plainOff:]); len(chunk) > 0 {
		s.plain.WriteString(plainText(chunk))
		s.plainOff += len(chunk)
	}
	return s.plain.String()
}

// waitText waits until the plain output contains want. It reports whether it
// does; the caller decides how to fail.
func (s *session) waitText(want string, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if strings.Contains(s.text(), want) {
			return true
		}
		time.Sleep(pollEvery)
	}
	return strings.Contains(s.text(), want)
}

// mustSee fails the test when want does not show up in d.
func (s *session) mustSee(want string, d time.Duration) {
	s.t.Helper()
	if !s.waitText(want, d) {
		s.t.Fatalf("%q not on the screen after %v; last output:\n%s", want, d, tail(s.text(), 1500))
	}
}

// waitExit waits for the process to end and returns its error (nil: status 0).
func (s *session) waitExit(d time.Duration) (exited bool, err error) {
	select {
	case <-s.done:
		s.mu.Lock()
		defer s.mu.Unlock()
		return true, s.exitErr
	case <-time.After(d):
		return false, nil
	}
}

// signal sends sig to the process only.
func (s *session) signal(sig syscall.Signal) { _ = s.cmd.Process.Signal(sig) }

// isReaped says the process was waited for, so its pid names nothing of ours.
func (s *session) isReaped() bool {
	select {
	case <-s.reaped:
		return true
	default:
		return false
	}
}

var errNoPty = errors.New("no pty")

// havePty reports whether a pty can be opened here.
func havePty() error {
	m, sl, err := openPty()
	if err != nil {
		return errNoPty
	}
	_ = sl.Close()
	return m.Close()
}

func tail(s string, n int) string {
	if len(s) > n {
		return s[len(s)-n:]
	}
	return s
}

// runPlain runs the binary without a terminal and returns stdout and stderr.
func runPlain(env []string, dir string, args ...string) (string, error) {
	cmd := command(env, dir, args)
	end := time.AfterFunc(20*time.Second, func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	})
	defer end.Stop()
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// typeText sends text one rune at a time.
func (s *session) typeText(text string) {
	s.t.Helper()
	for _, r := range text {
		s.send(string(r))
	}
}

// command opens the palette, types name and presses enter.
func (s *session) command(name string) {
	s.t.Helper()
	s.send(":")
	s.typeText(name)
	s.send("\r")
}

// tryQuit leaves the app with ctrl+c and reports whether it ended in time.
func (s *session) tryQuit() bool {
	s.send("\x03")
	ok, _ := s.waitExit(quitWithin)
	return ok
}

// quit is tryQuit that fails the test when the app does not end.
func (s *session) quit() {
	s.t.Helper()
	if !s.tryQuit() {
		s.t.Fatalf("the process did not exit after ctrl+c")
	}
}

// waitNew is waitText restricted to the output after offset mark.
func (s *session) waitNew(mark int, want string, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for {
		raw := s.rawOut()
		if mark <= len(raw) && strings.Contains(plainText(raw[mark:]), want) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(pollEvery)
	}
}

// readPeak is the VmHWM of the process, 0 when it is gone.
func (s *session) readPeak() int {
	if s.isReaped() { // the pid may belong to another process by now
		return 0
	}
	b, err := os.ReadFile("/proc/" + strconv.Itoa(s.cmd.Process.Pid) + "/status")
	if err != nil || s.isReaped() {
		return 0
	}
	// Until the exec has finished the process still carries the name and the
	// high-water mark of the test binary; only a read of "glabby" counts.
	if !strings.HasPrefix(string(b), "Name:\tglabby\n") {
		return 0
	}
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(l, "VmHWM:"); ok {
			n, _ := strconv.Atoi(strings.Fields(v)[0])
			return n
		}
	}
	return 0
}

// sample keeps the highest VmHWM while the process lives, because the file is
// gone once it exits.
func (s *session) sample() {
	for {
		if n := s.readPeak(); n > 0 {
			s.mu.Lock()
			s.peakKiB = max(s.peakKiB, n)
			s.mu.Unlock()
		}
		select {
		case <-s.done:
			return
		case <-time.After(30 * time.Millisecond):
		}
	}
}

// peakRSSKiB is the highest resident size of the process so far.
func (s *session) peakRSSKiB() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return max(s.peakKiB, s.readPeak())
}

// answersKeys opens the palette with a key and checks that the app draws the
// command list within d, then closes it again.
func (s *session) answersKeys(d time.Duration) bool {
	mark := s.rawLen()
	s.send(":", "m", "r")
	ok := s.waitNew(mark, "Merge requests", d)
	s.send("\x1b")
	return ok
}

// command is the binary under test with its environment and directory. It is a
// struct literal, not exec.Command: the path is the test's own build.
func command(env []string, dir string, args []string) *exec.Cmd {
	return &exec.Cmd{Path: binPath, Args: append([]string{"glabby"}, args...), Env: env, Dir: dir}
}

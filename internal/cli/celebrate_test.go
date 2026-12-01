package cli

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"gitlab.com/yagizkambak/glabby/internal/celebrate"
	"gitlab.com/yagizkambak/glabby/internal/ui"
)

type spyCloser struct{ closed atomic.Int32 }

func (s *spyCloser) Close() { s.closed.Add(1) }

func fakeLabEnv(wsl bool) labEnv {
	return labEnv{
		getenv:   func(string) string { return "" },
		goos:     "linux",
		lookPath: func(n string) (string, error) { return "/usr/bin/" + n, nil },
		readFile: func(string) ([]byte, error) {
			if wsl {
				return []byte("5.15.90.1-Microsoft-standard-WSL2\n"), nil
			}
			return []byte("6.1.0-generic\n"), nil
		},
	}
}

func TestWSLFromKernel(t *testing.T) {
	cases := []struct {
		name string
		read func(string) ([]byte, error)
		want bool
	}{
		{"microsoft kernel", fakeLabEnv(true).readFile, true},
		{"plain kernel", fakeLabEnv(false).readFile, false},
		{"unreadable", func(string) ([]byte, error) { return nil, os.ErrNotExist }, false},
	}
	t.Setenv("WSL_DISTRO_NAME", "Ubuntu") // a user variable must never decide
	for _, c := range cases {
		if got := detectWSL(c.read); got != c.want {
			t.Errorf("%s: detectWSL = %v, want %v", c.name, got, c.want)
		}
	}
	var asked string
	detectWSL(func(p string) ([]byte, error) { asked = p; return nil, os.ErrNotExist })
	if asked != "/proc/sys/kernel/osrelease" {
		t.Fatalf("read %q", asked)
	}
}

func TestSoundGates(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	dir := t.TempDir()
	for _, tc := range []struct {
		exp, sound, noBell bool
		wantPlayer         bool
	}{
		{false, false, false, false},
		{false, true, false, false},
		{false, true, true, false},
		{true, false, false, false},
		{true, false, true, false},
		{true, true, true, false},
		{true, true, false, true},
	} {
		cfg := filepath.Join(dir, "config.yaml")
		body := "contexts: []\n"
		if tc.sound {
			body += "celebrate_sound: true\n"
		}
		if err := os.WriteFile(cfg, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		exps := map[string]bool{}
		if tc.exp {
			exps["celebrate"] = true
		}
		var deps ui.Deps
		p := wireCelebrate(&deps, exps, cfg, tc.noBell, fakeLabEnv(false))
		if (p != nil) != tc.wantPlayer {
			t.Errorf("%+v: player = %v", tc, p != nil)
		}
		if (deps.Celebrator != nil) != tc.exp || (deps.Celebrated != nil) != tc.exp {
			t.Errorf("%+v: celebrator %v, celebrated %v", tc, deps.Celebrator != nil, deps.Celebrated != nil)
		}
	}
}

func TestPlayerClosedOnSIGTERM(t *testing.T) {
	spy := &spyCloser{}
	stop := closeOnSignal(spy, realSigHook(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Skipf("cannot signal ourselves: %v", err)
	}
	deadline := time.After(5 * time.Second)
	for spy.closed.Load() == 0 {
		select {
		case <-deadline:
			t.Fatal("SIGTERM did not close the player")
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func TestPlayerClosedOnPanic(t *testing.T) {
	spy := &spyCloser{}
	func() {
		defer func() {
			if recover() == nil {
				t.Error("panic was swallowed")
			}
		}()
		_ = runClosing(func() (tea.Model, error) { panic("boom") }, spy)
	}()
	if spy.closed.Load() != 1 {
		t.Fatalf("Close called %d times on panic, want 1", spy.closed.Load())
	}
	_ = runClosing(func() (tea.Model, error) { return nil, errors.New("x") }, spy)
	if spy.closed.Load() != 2 {
		t.Fatal("Close not called on a normal return")
	}
}

func TestPlayerErrorsHaveNoPath(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })

	env := fakeLabEnv(false)
	env.lookPath = func(n string) (string, error) { return "/nonexistent-secret-dir/" + n, nil }
	player := celebrate.NewPlayer(env.getenv, env.goos, env.lookPath, false)
	if player == nil {
		t.Fatal("no player")
	}
	c := &celebrator{player: player}
	c.run(ui.MelodyFor(ui.CelebrateProduction))
	if strings.Contains(logs.String(), "secret") || strings.Contains(logs.String(), "/") {
		t.Fatalf("log names a path: %q", logs.String())
	}
	if !strings.Contains(logs.String(), "celebration sound failed") {
		t.Fatalf("failure not logged at all: %q", logs.String())
	}
	player.Close()
	logs.Reset()
	c.run(ui.MelodyFor(ui.CelebrateProduction)) // ErrClosed
	if logs.Len() != 0 {
		t.Fatalf("ErrClosed is not silent: %q", logs.String())
	}
}

func TestCelebratorWithoutPlayerIsVisualOnly(t *testing.T) {
	c := &celebrator{}
	for _, k := range []ui.CelebrateKind{ui.CelebrateProduction, ui.CelebrateDecember} {
		d, sound := c.Play(k)
		if d != ui.MelodyFor(k).Duration() || sound {
			t.Fatalf("kind %d: d=%v sound=%v", k, d, sound)
		}
	}
}

func TestNoBellWithSoundIsVisualOnlyAndOffWritesNothing(t *testing.T) {
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	cfg := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(cfg, []byte("contexts: []\ncelebrate_sound: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var deps ui.Deps
	if p := wireCelebrate(&deps, map[string]bool{"celebrate": true}, cfg, true, fakeLabEnv(false)); p != nil {
		t.Fatal("--no-bell built a player")
	}
	d, sound := deps.Celebrator.Play(ui.CelebrateProduction)
	if d <= 0 || sound {
		t.Fatalf("Play = %v, %v: want a visual duration and no sound", d, sound)
	}
	var off ui.Deps
	wireCelebrate(&off, nil, cfg, false, fakeLabEnv(false))
	entries, _ := os.ReadDir(state)
	if len(entries) != 0 || off.Celebrator != nil || off.Celebrated != nil {
		t.Fatalf("experiment off touched state: %v", entries)
	}
}

func TestNoSignalHandlerWithoutPlayer(t *testing.T) {
	var notified, stopped int
	h := sigHook{
		notify: func(chan<- os.Signal, ...os.Signal) { notified++ },
		stop:   func(chan<- os.Signal) { stopped++ },
	}
	watchSignals(nil, h)()
	if notified != 0 || stopped != 0 {
		t.Fatalf("a signal handler was registered without a player (%d, %d)", notified, stopped)
	}
	player := celebrate.NewPlayer(fakeLabEnv(false).getenv, "linux", fakeLabEnv(false).lookPath, false)
	stop := watchSignals(player, h)
	if notified != 1 {
		t.Fatalf("notified = %d with a player", notified)
	}
	stop()
	if stopped != 1 {
		t.Fatalf("stopped = %d, want the handler released", stopped)
	}
}

func TestCelebratorBusyAnswersZero(t *testing.T) {
	c := &celebrator{player: &celebrate.Player{}}
	c.busy.Store(true)
	if d, ok := c.Play(ui.CelebrateProduction); d != 0 || ok {
		t.Fatalf("busy: %v %v", d, ok)
	}
}

package celebrate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

// MaxDuration is the longest melody the player accepts.
const MaxDuration = 10 * time.Second

const (
	killGrace   = 2 * time.Second // allowed on top of the melody length
	psKillGrace = 5 * time.Second // PowerShell needs seconds to start cold
	closeWait   = time.Second
	waitDelay   = time.Second
	// psScript uses .NET types only: a cmdlet would autoload a module, and the
	// module path may hold entries relative to the current directory.
	psScript    = `$i=[Console]::OpenStandardInput();$m=[IO.MemoryStream]::new();$i.CopyTo($m);$m.Position=0;[Media.SoundPlayer]::new($m).PlaySync()`
	tempPattern = "celebrate-"
)

var (
	// ErrBusy is returned while another melody is playing.
	ErrBusy = errors.New("celebrate: a melody is already playing")
	// ErrTooLong is returned for a melody longer than MaxDuration.
	ErrTooLong = errors.New("celebrate: melody is too long")
	// ErrClosed is returned by a Play that Close refused or stopped.
	ErrClosed = errors.New("celebrate: player is closed")
)

// envKeys are the only variables a helper inherits (when set).
var envKeys = []string{"PATH", "HOME", "XDG_RUNTIME_DIR", "PULSE_SERVER", "WAYLAND_DISPLAY", "DISPLAY", "SystemRoot", "TEMP"}

// Player runs a system audio helper. A nil *Player does nothing.
type Player struct {
	path     string
	args     []string // fixed argv without the program
	stdin    bool     // the WAV goes to standard input, else a temp file is appended to args
	env      []string
	dir      string        // the helper's working directory, never ours
	grace    time.Duration // killed this long after the melody should have ended
	mu       sync.Mutex
	playing  bool
	closed   bool
	cancel   context.CancelFunc
	finished chan struct{}
}

// NewPlayer picks the helper for the platform. It returns nil when there is
// none or the session is SSH (the sound would play on the wrong machine).
func NewPlayer(getenv func(string) string, goos string, lookPath func(string) (string, error), wsl bool) *Player {
	for _, k := range []string{"SSH_CONNECTION", "SSH_CLIENT", "SSH_TTY"} {
		if getenv(k) != "" {
			return nil
		}
	}
	p := &Player{env: minimalEnv(getenv), dir: "/", grace: killGrace}
	switch {
	case goos == "windows":
		p.useWindows(getenv("SystemRoot"), lookPath)
	case goos == "linux" && wsl:
		p.path = find(lookPath, "powershell.exe")
		p.usePowerShell()
	case goos == "darwin":
		p.path = find(lookPath, "afplay")
	case goos == "linux":
		if p.path = find(lookPath, "aplay"); p.path != "" {
			p.args, p.stdin = []string{"-q", "-"}, true
		} else {
			p.path = find(lookPath, "paplay")
		}
	}
	if p.path == "" {
		return nil
	}
	return p
}

var windowsRoot = regexp.MustCompile(`^[A-Za-z]:\\[^/:*?"<>|%;]+$`)

// useWindows takes PowerShell from the system directory, never from PATH, and
// pins the module path: unexpanded entries of the default one are relative.
func (p *Player) useWindows(root string, lookPath func(string) (string, error)) {
	if !windowsRoot.MatchString(root) {
		return
	}
	system := strings.TrimRight(root, `\`) + `\System32`
	path := system + `\WindowsPowerShell\v1.0\powershell.exe`
	if _, err := lookPath(path); err != nil {
		return
	}
	p.path, p.dir = path, system
	p.env = append(p.env, "PSModulePath="+system+`\WindowsPowerShell\v1.0\Modules`)
	p.usePowerShell()
}

func (p *Player) usePowerShell() {
	p.args = []string{"-NoProfile", "-NonInteractive", "-Command", psScript}
	p.stdin, p.grace = true, psKillGrace
}

func find(lookPath func(string) (string, error), name string) string {
	path, err := lookPath(name)
	if err != nil || !filepath.IsAbs(path) {
		return ""
	}
	return path
}

func minimalEnv(getenv func(string) string) []string {
	env := []string{} // non-nil: an empty Env still must not inherit ours
	for _, k := range envKeys {
		if v := getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	return env
}

// Play plays m and returns when it ends. It returns ErrBusy while another
// melody plays, ErrTooLong above MaxDuration and ErrClosed when Close came
// first or stopped it; a cancelled ctx stops it too.
func (p *Player) Play(ctx context.Context, m Melody) error {
	if p == nil {
		return nil
	}
	d := m.Duration()
	if d > MaxDuration {
		return ErrTooLong
	}
	ctx, cancel := context.WithTimeout(ctx, d+p.grace)
	defer cancel()
	if err := p.begin(cancel); err != nil {
		return err
	}
	defer p.end()
	err := p.run(ctx, m.WAV())
	if err != nil && p.isClosed() {
		return ErrClosed
	}
	return err
}

func (p *Player) begin(cancel context.CancelFunc) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return ErrClosed
	}
	if p.playing {
		return ErrBusy
	}
	p.playing, p.cancel, p.finished = true, cancel, make(chan struct{})
	return nil
}

func (p *Player) end() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.playing, p.cancel = false, nil
	close(p.finished)
}

func (p *Player) isClosed() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.closed
}

// run starts the helper; the temp file lives in a private directory that is
// removed on every path, a panic included.
func (p *Player) run(ctx context.Context, wav []byte) error {
	args := p.args
	cmd := exec.CommandContext(ctx, p.path) //nolint:gosec // path is absolute from LookPath, argv is fixed
	if p.stdin {
		cmd.Stdin = bytes.NewReader(wav)
	} else {
		dir, err := os.MkdirTemp("", tempPattern)
		if err != nil {
			return fmt.Errorf("celebrate: temp dir: %w", err)
		}
		defer func() { _ = os.RemoveAll(dir) }()
		// TMPDIR may be relative: the helper has another working directory and
		// must not read the path as an option.
		if dir, err = filepath.Abs(dir); err != nil {
			return fmt.Errorf("celebrate: temp dir: %w", err)
		}
		file := filepath.Join(dir, "melody.wav")
		if err := os.WriteFile(file, wav, 0o600); err != nil {
			return fmt.Errorf("celebrate: write melody: %w", err)
		}
		args = append(append([]string(nil), args...), file)
	}
	cmd.Args = append([]string{p.path}, args...)
	cmd.Env, cmd.Dir = p.env, p.dir
	cmd.WaitDelay = waitDelay
	isolate(cmd)
	// The parent-death signal (Linux) follows the thread that starts the child.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("celebrate: stopped: %w", ctx.Err())
		}
		return fmt.Errorf("celebrate: player failed: %w", err)
	}
	return nil
}

// Close stops a running melody, waits at most one second for it and refuses
// every later Play. It is safe to call more than once.
func (p *Player) Close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.closed = true
	cancel, done := p.cancel, p.finished
	p.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	select {
	case <-done:
	case <-time.After(closeWait):
	}
}

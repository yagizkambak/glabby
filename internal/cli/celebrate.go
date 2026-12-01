package cli

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/celebrate"
	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/experiments"
	"gitlab.com/yagizkambak/glabby/internal/state"
	"gitlab.com/yagizkambak/glabby/internal/ui"
)

// kernelRelease is where a WSL kernel names itself ("...-microsoft-standard-WSL2").
const kernelRelease = "/proc/sys/kernel/osrelease"

// labEnv is what the celebrate wiring reads from the machine (tests inject it).
type labEnv struct {
	getenv   func(string) string
	goos     string
	lookPath func(string) (string, error)
	readFile func(string) ([]byte, error)
}

func realLabEnv() labEnv {
	return labEnv{getenv: os.Getenv, goos: runtime.GOOS, lookPath: exec.LookPath, readFile: os.ReadFile}
}

// detectWSL reports a WSL kernel. It never looks at a user variable: WSL_DISTRO_NAME
// and friends can be set by anyone, the kernel string cannot.
func detectWSL(readFile func(string) ([]byte, error)) bool {
	data, err := readFile(kernelRelease)
	return err == nil && strings.Contains(strings.ToLower(string(data)), "microsoft")
}

// celebrator plays the melodies for the shell. A nil player keeps it visual only.
type celebrator struct {
	player *celebrate.Player
	busy   atomic.Bool
}

// Play starts the melody without blocking and returns its length. While a
// melody still plays it starts nothing and returns (0, false).
func (c *celebrator) Play(kind ui.CelebrateKind) (time.Duration, bool) {
	m := ui.MelodyFor(kind)
	if c.player == nil {
		return m.Duration(), false
	}
	if !c.busy.CompareAndSwap(false, true) {
		return 0, false
	}
	go c.run(m)
	return m.Duration(), true
}

// run plays m. Whatever goes wrong is dropped but for a fixed debug line: a
// player error can name a helper path, and the sound is only a bonus.
func (c *celebrator) run(m celebrate.Melody) {
	defer c.busy.Store(false)
	err := c.player.Play(context.Background(), m)
	if err != nil && !errors.Is(err, celebrate.ErrClosed) && !errors.Is(err, celebrate.ErrBusy) {
		slog.Debug("celebration sound failed")
	}
}

// wireCelebrate prepares the celebrate experiment. With the experiment off it
// does nothing: no state file is read, no player built. Sound needs
// celebrate_sound in the config and no --no-bell. It returns the player (nil
// without sound) for runClosing.
func wireCelebrate(deps *ui.Deps, exps map[string]bool, cfgPath string, noBell bool, env labEnv) *celebrate.Player {
	if !exps[experiments.Celebrate] {
		return nil
	}
	if c, err := state.DefaultCelebrated(); err == nil {
		deps.Celebrated = c
	}
	var player *celebrate.Player
	if cfg, err := config.LoadLenient(cfgPath); err == nil && cfg.CelebrateSound && !noBell {
		player = celebrate.NewPlayer(env.getenv, env.goos, env.lookPath, detectWSL(env.readFile))
	}
	deps.Celebrator, deps.MelodyNext = &celebrator{player: player}, new(ui.CelebrateKind)
	return player
}

// closeOnSignal closes c as soon as one of sigs arrives, so a melody does not
// outlive a terminated process. Bubble Tea ends the program on SIGINT and
// SIGTERM itself; runClosing then closes c again, which is harmless.
func closeOnSignal(c closer, h sigHook, sigs ...os.Signal) (stop func()) {
	ch := make(chan os.Signal, 1)
	h.notify(ch, sigs...)
	done := make(chan struct{})
	go func() {
		select {
		case <-ch:
			c.Close()
		case <-done:
		}
	}()
	return func() {
		h.stop(ch)
		close(done)
	}
}

// sigHook is signal registration, injectable for tests.
type sigHook struct {
	notify func(chan<- os.Signal, ...os.Signal)
	stop   func(chan<- os.Signal)
}

func realSigHook() sigHook { return sigHook{notify: signal.Notify, stop: signal.Stop} }

// watchSignals closes p on SIGTERM and SIGINT. Without a player it registers
// nothing, so the experiment off leaves signal handling exactly as it was.
func watchSignals(p *celebrate.Player, h sigHook) (stop func()) {
	if p == nil {
		return func() {}
	}
	return closeOnSignal(p, h, syscall.SIGTERM, syscall.SIGINT)
}

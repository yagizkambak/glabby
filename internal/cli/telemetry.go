package cli

import (
	"context"
	"log/slog"
	"net/http"
	"runtime"
	"strings"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/app"
	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/telemetry"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

// storeFile is the counts file in the state directory.
const storeFile = "telemetry.json"

// persistEvery is how often counts are merged into the state file.
const persistEvery = 30 * time.Second

// telemetryEnv is what wireTelemetry needs from the machine; tests inject it.
type telemetryEnv struct {
	getenv   func(string) string
	stateDir func() (string, error)
	now      func() time.Time
	client   *http.Client // nil: a plain client
	endpoint string
	lockWait time.Duration // store lock deadline; 0 is the default (tests shorten it)
}

// telemetryRun is the wired counter. Counter.SetEnabled is the seam for the
// first-run answer.
type telemetryRun struct {
	Counter *telemetry.Counter
	// Flush sends the completed days; run it in a goroutine.
	Flush func()
	// Stop saves the counts a last time.
	Stop func()
}

// wireTelemetry builds the counter unless DO_NOT_TRACK or --no-telemetry rule
// telemetry out. The counter starts enabled only when the config says "on";
// while it is off nothing is read, created, written or sent, and the install
// id is created on the first send, not at start. It returns nil when there is
// no counter.
func wireTelemetry(deps *ui.Deps, cfgPath string, noFlag bool, env telemetryEnv) *telemetryRun {
	cfg, err := config.LoadLenient(cfgPath)
	if err != nil || !telemetry.Enabled(config.Config{Telemetry: "on"}, env.getenv, noFlag) {
		return nil
	}
	dir, err := env.stateDir()
	if err != nil {
		return nil
	}
	on := telemetry.Enabled(*cfg, env.getenv, noFlag)
	c := telemetry.New(env.store(dir), func() bool { return on }, env.now)
	c.SetMeta(telemetry.Meta{Version: strings.TrimPrefix(app.Version, "v"), OS: runtime.GOOS, Arch: runtime.GOARCH, Theme: knownTheme()})
	c.SetScreens(ui.ScreenNames())
	c.SetConsent(func() bool {
		cur, err := config.LoadLenient(cfgPath)
		return err == nil && telemetry.Enabled(*cur, env.getenv, noFlag)
	})
	c.SetIDSource(func() (string, error) { return telemetry.InstallID(dir) })
	// A `telemetry reset` or a choice in another terminal starts a new
	// generation: counts gathered before it are dropped, never saved or sent.
	// The id peek also stops a flush whose id was replaced by other means.
	c.SetIDPeek(func() string { id, _ := telemetry.ReadInstallID(dir); return id })
	if on {
		c.SyncGeneration()
	}
	deps.Telemetry = c
	sender := telemetry.HTTPSender(env.endpoint, env.client)
	run := &telemetryRun{Counter: c}
	run.Flush = func() {
		if err := c.Flush(context.Background(), sender); err != nil {
			slog.Debug("telemetry flush failed")
		}
	}
	stop := c.Run(persistEvery)
	run.Stop = stop
	return run
}

// knownTheme is the theme in effect (resolveTheme has applied it) when it is
// a built-in one, else "".
func knownTheme() string {
	if p, ok := theme.Lookup(theme.Current()); ok {
		return p.Name
	}
	return ""
}

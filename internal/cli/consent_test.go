package cli

import (
	"os"
	"path/filepath"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/ui"
)

type consentFixture struct {
	run *telemetryRun
	cfg string
	dir string
	env telemetryEnv
}

func newConsentFixture(t *testing.T, cfgBody, dnt string, opts ...func(*telemetryEnv)) consentFixture {
	t.Helper()
	cfg := telemetryCfg(t, cfgBody)
	env, dir := testTelemetryEnv(t, dnt, "")
	for _, o := range opts {
		o(&env)
	}
	var deps ui.Deps
	run := wireTelemetry(&deps, cfg, false, env)
	if run != nil {
		t.Cleanup(run.Stop)
	}
	return consentFixture{run: run, cfg: cfg, dir: dir, env: env}
}

func TestConsentNotShownWhenDNT(t *testing.T) {
	cases := []struct {
		name, cfg string
		dnt       string
		flag      bool
		tty       bool
		noRun     bool
		wantAsked bool
	}{
		{name: "due", tty: true, wantAsked: true},
		{name: "DO_NOT_TRACK", dnt: "1", tty: true},
		{name: "flag", flag: true, tty: true},
		{name: "not a terminal", tty: false},
		{name: "no counter", tty: true, noRun: true},
		{name: "already on", cfg: "telemetry: \"on\"\n", tty: true},
		{name: "already off", cfg: "telemetry: \"off\"\n", tty: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newConsentFixture(t, tc.cfg, "")
			if tc.dnt != "" { // DO_NOT_TRACK arrives after wiring: the question must still not be asked
				f.env.getenv = func(k string) string {
					if k == "DO_NOT_TRACK" {
						return tc.dnt
					}
					return ""
				}
			}
			run := f.run
			if tc.noRun {
				run = nil
			}
			if got := len(consentOptions(run, f.cfg, tc.flag, tc.tty, f.env)) == 1; got != tc.wantAsked {
				t.Fatalf("asked = %v, want %v", got, tc.wantAsked)
			}
		})
	}
}

func TestWireTelemetryUnderDNTCreatesNothing(t *testing.T) {
	f := newConsentFixture(t, "", "1")
	if f.run != nil || exists(f.dir) {
		t.Fatal("telemetry was wired under DO_NOT_TRACK")
	}
}

func TestConsentSavesChoice(t *testing.T) {
	f := newConsentFixture(t, "", "")
	if err := consentSaver(f.cfg, f.run.Counter, f.env)(true); err != nil {
		t.Fatal(err)
	}
	got := loadCfg(t, f.cfg)
	if got.Telemetry != "on" || got.TelemetryChosen != "2026-11-28" {
		t.Fatalf("config %+v", got)
	}
	if !f.run.Counter.IsEnabled() {
		t.Fatal("counter still off")
	}
	if hasCounts(t, f.dir) {
		t.Fatal("a yes created counts before anything was counted")
	}
}

func TestConsentNoCreatesNothing(t *testing.T) {
	f := newConsentFixture(t, "", "")
	if err := consentSaver(f.cfg, f.run.Counter, f.env)(false); err != nil {
		t.Fatal(err)
	}
	got := loadCfg(t, f.cfg)
	if got.Telemetry != "off" || got.TelemetryChosen != "2026-11-28" {
		t.Fatalf("config %+v", got)
	}
	if f.run.Counter.IsEnabled() {
		t.Fatal("counter on after a no")
	}
	// No state dir, lock, install id or counts file.
	if exists(f.dir) || exists(filepath.Join(f.dir, "install_id")) || exists(filepath.Join(f.dir, storeFile+".lock")) {
		t.Fatal("a no created state")
	}
	f.run.Counter.Screen("pipelines")
	if err := f.run.Counter.Persist(); err != nil || exists(f.dir) {
		t.Fatalf("a counter that was told no wrote: %v", err)
	}
}

func TestConsentConfigFailureKeepsCounterOff(t *testing.T) {
	f := newConsentFixture(t, "", "")
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := consentSaver(filepath.Join(blocker, "config.yaml"), f.run.Counter, f.env)(true); err == nil {
		t.Fatal("no error for an unwritable config")
	}
	if f.run.Counter.IsEnabled() {
		t.Fatal("counter enabled although the choice was not saved")
	}
}

func TestConsentYesClearsStaleCounts(t *testing.T) {
	f := newConsentFixture(t, "", "")
	seedCounts(t, f.dir, f.env.now())
	if err := consentSaver(f.cfg, f.run.Counter, f.env)(true); err != nil {
		t.Fatal(err)
	}
	if hasCounts(t, f.dir) {
		t.Fatal("counts from before the consent survived a yes")
	}
}

func TestConsentNotAskedAgainForHandWrittenOff(t *testing.T) {
	for _, v := range []string{"OFF", "no", "false", "Off"} {
		f := newConsentFixture(t, "telemetry: "+v+"\n", "")
		if got := consentOptions(f.run, f.cfg, false, true, f.env); got != nil {
			t.Fatalf("asked again for telemetry: %s", v)
		}
	}
}

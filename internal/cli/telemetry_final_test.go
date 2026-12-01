package cli

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/fsutil"
	"gitlab.com/yagizkambak/glabby/internal/telemetry"
	"gitlab.com/yagizkambak/glabby/internal/ui"
)

// stuckLock holds the store lock for the whole test and shortens the wait.
func stuckLock(t *testing.T, env *telemetryEnv, dir string) {
	t.Helper()
	env.lockWait = 50 * time.Millisecond
	unlock, err := fsutil.Lock(filepath.Join(dir, storeFile+".lock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(unlock)
}

// A "no" whose clean-up fails still saved the choice: the toast must not say
// it was not saved.
func TestConsentNoWithAStuckLockSaysTheChoiceIsOff(t *testing.T) {
	f := newConsentFixture(t, "", "", func(e *telemetryEnv) { e.lockWait = 50 * time.Millisecond })
	seedCounts(t, f.dir, f.env.now().AddDate(0, 0, -1))
	stuckLock(t, &f.env, f.dir)
	err := consentSaver(f.cfg, f.run.Counter, f.env)(false)
	var ce ui.ConsentError
	if err == nil || !errors.As(err, &ce) || ce.Error() != offNotCleaned {
		t.Fatalf("error %v, want the off-but-not-cleaned text", err)
	}
	if got := loadCfg(t, f.cfg); got.Telemetry != "off" {
		t.Fatalf("config %+v", got)
	}
}

func TestConsentYesWithAStuckLockSaysNothingWasSaved(t *testing.T) {
	f := newConsentFixture(t, "", "", func(e *telemetryEnv) { e.lockWait = 50 * time.Millisecond })
	seedCounts(t, f.dir, f.env.now().AddDate(0, 0, -1))
	stuckLock(t, &f.env, f.dir)
	err := consentSaver(f.cfg, f.run.Counter, f.env)(true)
	var ce ui.ConsentError
	if err == nil || !errors.As(err, &ce) || ce.Error() != "could not save the telemetry choice" {
		t.Fatalf("error %v", err)
	}
	if got := loadCfg(t, f.cfg); got.Telemetry == "on" {
		t.Fatal("the choice was saved although the counts could not be dropped")
	}
}

func TestTelemetryResetWhenOnlyTheIDCannotBeReplaced(t *testing.T) {
	env, dir := testTelemetryEnv(t, "", "")
	writeID(t, dir)
	seedCounts(t, dir, env.now())
	if err := os.Mkdir(filepath.Join(dir, "install_id.lock"), 0o700); err != nil { // the id cannot be locked
		t.Fatal(err)
	}
	_, err := runTelemetry(t, telemetryCfg(t, "telemetry: \"on\"\n"), env, "telemetry", "reset")
	want := "the pending counts were deleted, but the install id could not be replaced"
	if err == nil || err.Error() != want {
		t.Fatalf("error %v, want %q", err, want)
	}
	if hasCounts(t, dir) {
		t.Fatal("the counts were kept")
	}
}

// The wired counter reads the choice after the generation: the config turns
// off while the counter is being wired.
func TestWireTelemetryReadsTheChoiceAfterTheGeneration(t *testing.T) {
	path := telemetryCfg(t, "telemetry: \"on\"\n")
	env, dir := testTelemetryEnv(t, "", "")
	inner := env.stateDir
	env.stateDir = func() (string, error) { // another terminal: save off, clear, bump
		if err := saveTelemetryChoice(path, false, env.now()); err != nil {
			t.Error(err)
		}
		return inner()
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var deps ui.Deps
	run := wireTelemetry(&deps, path, false, env)
	if run == nil {
		t.Fatal("not wired")
	}
	defer run.Stop()
	if run.Counter.IsEnabled() {
		t.Fatal("the counter stayed on although the config turned off during the wiring")
	}
	if cfg, _ := config.LoadLenient(path); cfg.Telemetry != "off" {
		t.Fatal("test setup")
	}
}

func TestOneDoNotTrackRule(t *testing.T) {
	for _, tc := range []struct {
		v    string
		want bool
	}{{"", false}, {"0", false}, {"1", true}, {"true", true}, {" ", true}} {
		get := func(string) string { return tc.v }
		if got := telemetry.DoNotTrack(get); got != tc.want {
			t.Errorf("DoNotTrack(%q) = %v", tc.v, got)
		}
		if got := telemetry.Enabled(config.Config{Telemetry: "on"}, get, false); got == tc.want {
			t.Errorf("Enabled and DoNotTrack disagree for %q", tc.v)
		}
	}
}

// The wired counter takes only the app's own screen names.
func TestWireTelemetryLimitsScreenNames(t *testing.T) {
	path := telemetryCfg(t, "telemetry: \"on\"\n")
	env, dir := testTelemetryEnv(t, "", "")
	var deps ui.Deps
	run := wireTelemetry(&deps, path, false, env)
	defer run.Stop()
	deps.Telemetry.Screen("secret_project")
	deps.Telemetry.Screen("pipelines")
	if err := run.Counter.Persist(); err != nil {
		t.Fatal(err)
	}
	d, err := env.store(dir).Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range d.Days {
		if _, bad := k.Screens["secret_project"]; bad || k.Screens["pipelines"] != 1 {
			t.Fatalf("screens %v", k.Screens)
		}
	}
}

func TestEveryModuleNameIsACountableScreen(t *testing.T) {
	names := map[string]bool{}
	for _, n := range ui.ScreenNames() {
		names[n] = true
	}
	for _, m := range realModules() {
		if !names[m.Name] {
			t.Errorf("module %q is not in ui.ScreenNames", m.Name)
		}
	}
}

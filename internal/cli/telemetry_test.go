package cli

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/telemetry"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

func telemetryCfg(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func testTelemetryEnv(t *testing.T, dnt, endpoint string) (telemetryEnv, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "state")
	return telemetryEnv{
		getenv: func(k string) string {
			if k == "DO_NOT_TRACK" {
				return dnt
			}
			return ""
		},
		stateDir: func() (string, error) { return dir, nil },
		now:      func() time.Time { return time.Date(2026, 11, 28, 10, 0, 0, 0, time.Local) },
		endpoint: endpoint,
	}, dir
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// hasCounts reports whether the state directory holds any counts. A state with
// only a generation (written by a reset or by turning telemetry on) has none.
func hasCounts(t *testing.T, dir string) bool {
	t.Helper()
	d, err := telemetry.NewFileStore(filepath.Join(dir, storeFile)).Load()
	if err != nil {
		t.Fatal(err)
	}
	return len(d.Days) > 0
}

func TestWireTelemetryBlockedBuildsNothing(t *testing.T) {
	cases := []struct {
		name, dnt string
		flag      bool
	}{{"do not track", "1", false}, {"flag", "", true}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := telemetryCfg(t, "telemetry: \"on\"\n")
			env, dir := testTelemetryEnv(t, tc.dnt, "")
			var deps ui.Deps
			if run := wireTelemetry(&deps, path, tc.flag, env); run != nil || deps.Telemetry != nil {
				t.Fatal("telemetry was wired")
			}
			if exists(dir) {
				t.Fatal("the state directory was created")
			}
		})
	}
}

func TestWireTelemetryOffTouchesNothingUntilEnabled(t *testing.T) {
	for _, cfg := range []string{"", "telemetry: \"off\"\n"} {
		path := telemetryCfg(t, cfg)
		env, dir := testTelemetryEnv(t, "", "")
		var deps ui.Deps
		run := wireTelemetry(&deps, path, false, env)
		if run == nil || run.Counter.IsEnabled() {
			t.Fatal("want a disabled counter")
		}
		deps.Telemetry.Screen("pipelines")
		run.Flush()
		run.Stop()
		if exists(dir) {
			t.Fatalf("a disabled counter created %s", dir)
		}
		if err := os.WriteFile(path, []byte("telemetry: \"on\"\n"), 0o600); err != nil { // the first-run answer saves "yes"
			t.Fatal(err)
		}
		if err := run.Counter.SetEnabled(true); err != nil {
			t.Fatal(err)
		}
		deps.Telemetry.Screen("pipelines")
		if run.Counter.Persist() != nil || !exists(filepath.Join(dir, "telemetry.json")) {
			t.Fatal("enabling did not start recording")
		}
	}
}

func TestWireTelemetryOnCountsAndFlushes(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	path := telemetryCfg(t, "telemetry: \"on\"\n")
	env, dir := testTelemetryEnv(t, "0", srv.URL)
	var deps ui.Deps
	run := wireTelemetry(&deps, path, false, env)
	if run == nil || !run.Counter.IsEnabled() {
		t.Fatal("telemetry was not wired")
	}
	deps.Telemetry.Screen("pipelines")
	run.Flush() // today's counts are not sent, so no id is needed yet
	run.Stop()
	if !exists(filepath.Join(dir, "telemetry.json")) || hits.Load() != 0 || exists(filepath.Join(dir, "install_id")) {
		t.Fatalf("hits=%d", hits.Load())
	}
	if cfg, _ := config.LoadLenient(path); cfg.Telemetry != "on" {
		t.Fatal("config changed")
	}
}

func TestKnownThemeIsTheOneInEffect(t *testing.T) {
	t.Cleanup(func() { _ = theme.Apply("") })
	if knownTheme() != theme.Default {
		t.Fatalf("knownTheme = %q", knownTheme())
	}
	names := theme.Names()
	if err := theme.Apply(names[len(names)-1]); err != nil || knownTheme() != names[len(names)-1] {
		t.Fatalf("knownTheme = %q, err %v", knownTheme(), err)
	}
}

func TestWireTelemetryHonoursAnOptOutMadeElsewhere(t *testing.T) {
	path := telemetryCfg(t, "telemetry: \"on\"\n")
	env, dir := testTelemetryEnv(t, "", "")
	var deps ui.Deps
	run := wireTelemetry(&deps, path, false, env)
	deps.Telemetry.Screen("pipelines")
	if err := os.WriteFile(path, []byte("telemetry: \"off\"\n"), 0o600); err != nil { // another instance
		t.Fatal(err)
	}
	run.Stop() // the final save
	if hasCounts(t, dir) {
		t.Fatal("the final save wrote counts after an opt-out")
	}
}

// Counts after the start reach the file on the first save: the counter read
// the store's generation when it was wired.
func TestWireTelemetryTakesTheStoresGeneration(t *testing.T) {
	path := telemetryCfg(t, "telemetry: \"on\"\n")
	env, dir := testTelemetryEnv(t, "", "")
	if err := telemetry.NewFileStore(filepath.Join(dir, storeFile)).Bump(nil); err != nil {
		t.Fatal(err)
	}
	var deps ui.Deps
	run := wireTelemetry(&deps, path, false, env)
	defer run.Stop()
	deps.Telemetry.Screen("pipelines")
	if err := run.Counter.Persist(); err != nil || !hasCounts(t, dir) {
		t.Fatalf("the first counts after the start were dropped: %v", err)
	}
}

// A reset by an older glabby replaces the id without a new generation; the
// wired id check still stops the flush after the first send.
func TestWiredFlushStopsWhenTheIDIsReplaced(t *testing.T) {
	var hits atomic.Int32
	var dir string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if hits.Add(1) == 1 {
			if _, err := telemetry.ResetInstallID(dir); err != nil {
				t.Error(err)
			}
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	path := telemetryCfg(t, "telemetry: \"on\"\n")
	var env telemetryEnv
	env, dir = testTelemetryEnv(t, "", srv.URL)
	writeID(t, dir)
	seedCounts(t, dir, env.now().AddDate(0, 0, -2), env.now().AddDate(0, 0, -1))
	var deps ui.Deps
	run := wireTelemetry(&deps, path, false, env)
	defer run.Stop()
	run.Flush()
	if hits.Load() != 1 {
		t.Fatalf("%d payloads sent, want 1: the replaced id must stop the flush", hits.Load())
	}
}

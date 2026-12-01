package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/telemetry"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

const fixedID = "3f1c9a2e-7b4d-4e21-9c0a-5d8e1f6a2b70"

func runTelemetry(t *testing.T, cfgPath string, env telemetryEnv, args ...string) (string, error) {
	t.Helper()
	var out, errb bytes.Buffer
	root := NewRoot(Streams{In: strings.NewReader(""), Out: &out, Err: &errb},
		func(o *options) { o.telEnv = &env })
	root.SetArgs(append([]string{"--config", cfgPath}, args...))
	err := root.Execute()
	return out.String(), err
}

func loadCfg(t *testing.T, path string) config.Config {
	t.Helper()
	cfg, err := config.LoadLenient(path)
	if err != nil {
		t.Fatal(err)
	}
	return *cfg
}

// seedCounts writes counts for the given days into the state dir.
func seedCounts(t *testing.T, dir string, days ...time.Time) {
	t.Helper()
	for _, d := range days {
		day := d
		c := telemetry.New(telemetry.NewFileStore(filepath.Join(dir, storeFile)), func() bool { return true }, func() time.Time { return day })
		c.SetMeta(telemetry.Meta{Version: "0.9.0", OS: runtime.GOOS, Arch: runtime.GOARCH, Theme: "tech-innovation"})
		c.SyncGeneration()
		c.Screen("pipelines")
		c.Screen("pipelines")
		c.Action("retry_job")
		if err := c.Persist(); err != nil {
			t.Fatal(err)
		}
	}
}

func writeID(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "install_id"), []byte(fixedID+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestTelemetryShowOutput(t *testing.T) {
	cfg := telemetryCfg(t, "telemetry: \"on\"\ntelemetry_chosen: \"2026-11-28\"\n")
	env, dir := testTelemetryEnv(t, "", "")
	writeID(t, dir)
	seedCounts(t, dir, env.now())
	out, err := runTelemetry(t, cfg, env, "telemetry", "show")
	if err != nil {
		t.Fatal(err)
	}
	out = strings.ReplaceAll(out, `"`+runtime.GOOS+`"`, `"OS"`)
	out = strings.ReplaceAll(out, `"`+runtime.GOARCH+`"`, `"ARCH"`)
	uitest.Golden(t, "testdata/telemetry_show.golden", out)
}

func TestTelemetryShowLabelsOnlyTodayAsNotYetSent(t *testing.T) {
	for _, tc := range []struct{ name, endpoint, label string }{
		{"no endpoint", "", "\nso far:\n"},
		{"endpoint", "https://insights.example", "\nso far; sent after today:\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := telemetryCfg(t, "telemetry: \"on\"\ntelemetry_chosen: \"2026-11-28\"\n")
			env, dir := testTelemetryEnv(t, "", tc.endpoint)
			writeID(t, dir)
			seedCounts(t, dir, env.now().AddDate(0, 0, -1), env.now())
			out, err := runTelemetry(t, cfg, env, "telemetry", "show")
			if err != nil {
				t.Fatal(err)
			}
			at := strings.Index(out, tc.label)
			if strings.Count(out, "so far") != 1 || at < strings.Index(out, `"day": "2026-11-27"`) ||
				at > strings.Index(out, `"day": "2026-11-28"`) {
				t.Fatalf("only today's entry gets the label, right above it:\n%s", out)
			}
		})
	}
}

func TestTelemetryShowReasons(t *testing.T) {
	cases := []struct {
		name, cfg, dnt, flag, want string
	}{
		{"unset", "", "", "", "telemetry  unset   (not asked yet · DO_NOT_TRACK not set · --no-telemetry not set)"},
		{"off", "telemetry: \"off\"\ntelemetry_chosen: \"2026-11-28\"\n", "", "", "telemetry  off   (chosen 2026-11-28 · DO_NOT_TRACK not set"},
		{"dnt wins", "telemetry: \"on\"\ntelemetry_chosen: \"2026-11-28\"\n", "1", "", "telemetry  off   (chosen 2026-11-28 · DO_NOT_TRACK set"},
		{"dnt 0 does not", "telemetry: \"on\"\ntelemetry_chosen: \"2026-11-28\"\n", "0", "", "telemetry  on   (chosen 2026-11-28 · DO_NOT_TRACK not set"},
		{"flag wins", "telemetry: \"on\"\ntelemetry_chosen: \"2026-11-28\"\n", "", "--no-telemetry", "· --no-telemetry set)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env, dir := testTelemetryEnv(t, tc.dnt, "")
			args := []string{"telemetry", "show"}
			if tc.flag != "" {
				args = append(args, tc.flag)
			}
			out, err := runTelemetry(t, telemetryCfg(t, tc.cfg), env, args...)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out, tc.want) {
				t.Fatalf("missing %q in\n%s", tc.want, out)
			}
			if exists(dir) {
				t.Fatal("show created the state directory")
			}
		})
	}
}

func TestTelemetryShowEndpointAndNothingWhenOff(t *testing.T) {
	env, dir := testTelemetryEnv(t, "", "https://insights.example")
	seedCounts(t, dir, env.now())
	out, err := runTelemetry(t, telemetryCfg(t, "telemetry: \"off\"\n"), env, "telemetry", "show")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "endpoint   https://insights.example   (does not read or log IP addresses)") {
		t.Fatalf("endpoint line:\n%s", out)
	}
	if strings.Contains(out, "install_id") || !strings.Contains(out, "nothing: telemetry is off") {
		t.Fatalf("a payload was shown while off:\n%s", out)
	}
}

func TestTelemetryShowLeaksNothing(t *testing.T) {
	cfg := telemetryCfg(t, "telemetry: \"on\"\ntelemetry_chosen: \"2026-11-28\"\ncontexts:\n  - name: work\n    host: secret-host.example\n    project: top/secret-project\ncurrent-context: work\n")
	env, dir := testTelemetryEnv(t, "", "")
	seedCounts(t, dir, env.now())
	out, err := runTelemetry(t, cfg, env, "telemetry", "show")
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"secret-host", "secret-project", "work", "glpat"} {
		if strings.Contains(out, bad) {
			t.Fatalf("show printed %q:\n%s", bad, out)
		}
	}
	if !exists(filepath.Join(dir, storeFile)) {
		t.Fatal("seed lost")
	}
}

func TestTelemetryResetNewID(t *testing.T) {
	env, dir := testTelemetryEnv(t, "", "")
	writeID(t, dir)
	seedCounts(t, dir, env.now())
	out, err := runTelemetry(t, telemetryCfg(t, "telemetry: \"on\"\n"), env, "telemetry", "reset")
	if err != nil {
		t.Fatal(err)
	}
	id, ok := telemetry.ReadInstallID(dir)
	if !ok || id == fixedID {
		t.Fatalf("install id %q (ok=%v), want a new valid one", id, ok)
	}
	if hasCounts(t, dir) {
		t.Fatal("pending counts were kept")
	}
	if strings.Contains(out, id) || strings.Contains(out, fixedID) {
		t.Fatalf("reset printed an id:\n%s", out)
	}
}

// With no id yet a reset still ends the epoch: a running instance that has
// counted but not saved would otherwise save those counts afterwards and send
// them under the id created at the first send. It writes a state with a
// generation and no counts, and no install id.
func TestTelemetryResetWithoutIDCreatesOnlyAGeneration(t *testing.T) {
	env, dir := testTelemetryEnv(t, "", "")
	if _, err := runTelemetry(t, telemetryCfg(t, ""), env, "telemetry", "reset"); err != nil {
		t.Fatal(err)
	}
	if hasCounts(t, dir) || exists(filepath.Join(dir, "install_id")) {
		t.Fatal("reset without an id created counts or an id")
	}
}

func TestSetTelemetryOffDeletesPending(t *testing.T) {
	cfg := telemetryCfg(t, "telemetry: \"on\"\n")
	env, dir := testTelemetryEnv(t, "", "")
	seedCounts(t, dir, env.now().AddDate(0, 0, -1), env.now())
	out, err := runTelemetry(t, cfg, env, "config", "set-telemetry", "off")
	if err != nil {
		t.Fatal(err)
	}
	if want := "telemetry off. Nothing more will be sent; pending counts were deleted.\n"; out != want {
		t.Fatalf("output %q, want %q", out, want)
	}
	if hasCounts(t, dir) {
		t.Fatal("pending counts survived")
	}
	got := loadCfg(t, cfg)
	if got.Telemetry != "off" || got.TelemetryChosen != "2026-11-28" {
		t.Fatalf("config %+v", got)
	}
}

func TestSetTelemetryOffCreatesNothingWhenNoState(t *testing.T) {
	env, dir := testTelemetryEnv(t, "", "")
	if _, err := runTelemetry(t, telemetryCfg(t, ""), env, "config", "set-telemetry", "off"); err != nil {
		t.Fatal(err)
	}
	if exists(dir) {
		t.Fatal("off created a state directory")
	}
}

func TestSetTelemetryOn(t *testing.T) {
	cfg := telemetryCfg(t, "")
	env, dir := testTelemetryEnv(t, "", "")
	out, err := runTelemetry(t, cfg, env, "config", "set-telemetry", "on")
	if err != nil {
		t.Fatal(err)
	}
	if got := loadCfg(t, cfg); got.Telemetry != "on" || got.TelemetryChosen != "2026-11-28" {
		t.Fatalf("config %+v", got)
	}
	if !strings.Contains(out, "telemetry show") || hasCounts(t, dir) {
		t.Fatalf("out %q, counts created: %v", out, hasCounts(t, dir))
	}
	env2, _ := testTelemetryEnv(t, "1", "")
	out, _ = runTelemetry(t, cfg, env2, "config", "set-telemetry", "on")
	if !strings.Contains(out, "DO_NOT_TRACK is set") {
		t.Fatalf("no DO_NOT_TRACK note:\n%s", out)
	}
}

func TestSetTelemetryRefusesOtherValues(t *testing.T) {
	for _, v := range []string{"maybe", "ON", "1", "true", ""} {
		cfg := telemetryCfg(t, "")
		env, _ := testTelemetryEnv(t, "", "")
		if _, err := runTelemetry(t, cfg, env, "config", "set-telemetry", v); err == nil {
			t.Fatalf("%q accepted", v)
		}
		if got := loadCfg(t, cfg); got.Telemetry != "" {
			t.Fatalf("%q changed the config: %+v", v, got)
		}
	}
	env, _ := testTelemetryEnv(t, "", "")
	if _, err := runTelemetry(t, telemetryCfg(t, ""), env, "config", "set-telemetry"); err == nil {
		t.Fatal("no argument accepted")
	}
}

func TestTelemetryShowPrintsNoRawConfigText(t *testing.T) {
	cfg := telemetryCfg(t, "telemetry: \"on\"\ntelemetry_chosen: \"\\e]52;c;ZXZpbA==\\a\\e[31m\"\n")
	env, _ := testTelemetryEnv(t, "", "")
	out, err := runTelemetry(t, cfg, env, "telemetry", "show")
	if err != nil {
		t.Fatal(err)
	}
	if uitest.Dirty(out) || strings.Contains(out, "ZXZp") || !strings.Contains(out, "chosen (date unknown)") {
		t.Fatalf("raw config text reached stdout: %q", out)
	}
}

func TestTelemetryShowMissingIDNoteIsNotEscaped(t *testing.T) {
	cfg := telemetryCfg(t, "telemetry: \"on\"\ntelemetry_chosen: \"2026-11-28\"\n")
	env, dir := testTelemetryEnv(t, "", "")
	seedCounts(t, dir, env.now())
	out, err := runTelemetry(t, cfg, env, "telemetry", "show")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, noIDText) || strings.Contains(out, `\u003c`) {
		t.Fatalf("id note escaped or missing:\n%s", out)
	}
}

func TestTelemetryShowFiltersLikeFlush(t *testing.T) {
	cfg := telemetryCfg(t, "telemetry: \"on\"\ntelemetry_chosen: \"2026-11-28\"\n")
	env, dir := testTelemetryEnv(t, "", "")
	days := []time.Time{time.Date(2024, 1, 1, 10, 0, 0, 0, time.Local), time.Date(2026, 12, 30, 10, 0, 0, 0, time.Local)}
	for d := 1; d <= 9; d++ {
		days = append(days, time.Date(2026, 11, d, 10, 0, 0, 0, time.Local))
	}
	seedCounts(t, dir, days...)
	out, err := runTelemetry(t, cfg, env, "telemetry", "show")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(out, `"install_id"`); n != 7 {
		t.Fatalf("show printed %d payloads, want 7", n)
	}
	for _, bad := range []string{"2024-01-01", "2026-12-30", "2026-11-08", "2026-11-09"} {
		if strings.Contains(out, bad) {
			t.Fatalf("show printed %s, which a flush would not send:\n%s", bad, out)
		}
	}
}

func TestResetHoldsForARunningInstance(t *testing.T) {
	cfg := telemetryCfg(t, "telemetry: \"on\"\n")
	env, dir := testTelemetryEnv(t, "", "")
	writeID(t, dir)
	var deps ui.Deps
	run := wireTelemetry(&deps, cfg, false, env)
	if run == nil {
		t.Fatal("not wired")
	}
	defer run.Stop()
	run.Counter.Screen("pipelines") // counted under the old id, not yet saved
	if _, err := runTelemetry(t, cfg, env, "telemetry", "reset"); err != nil {
		t.Fatal(err)
	}
	if err := run.Counter.Persist(); err != nil {
		t.Fatal(err)
	}
	if hasCounts(t, dir) {
		t.Fatal("counts gathered before the reset were saved under the new id")
	}
	run.Counter.Screen("pipelines")
	if err := run.Counter.Persist(); err != nil || !hasCounts(t, dir) {
		t.Fatalf("counts after the reset must be kept: %v", err)
	}
}

func TestSetTelemetryOnClearsCountsKeptWhileNotOn(t *testing.T) {
	cases := []struct {
		name, cfg string
		kept      bool
	}{
		{"from unset", "", false},
		{"from off", "telemetry: \"off\"\n", false},
		{"from on", "telemetry: \"on\"\n", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env, dir := testTelemetryEnv(t, "", "")
			seedCounts(t, dir, env.now())
			if _, err := runTelemetry(t, telemetryCfg(t, tc.cfg), env, "config", "set-telemetry", "on"); err != nil {
				t.Fatal(err)
			}
			if got := hasCounts(t, dir); got != tc.kept {
				t.Fatalf("counts kept = %v, want %v", got, tc.kept)
			}
		})
	}
}

// With the store lock stuck the counts cannot be deleted; the user is told the
// choice itself was saved.
func TestSetTelemetryOffWithAStuckLockSaysSo(t *testing.T) {
	cfg := telemetryCfg(t, "telemetry: \"on\"\n")
	env, dir := testTelemetryEnv(t, "", "")
	seedCounts(t, dir, env.now().AddDate(0, 0, -1))
	stuckLock(t, &env, dir)
	_, err := runTelemetry(t, cfg, env, "config", "set-telemetry", "off")
	if err == nil || err.Error() != "telemetry is off, but the pending counts could not be deleted" {
		t.Fatalf("error %v", err)
	}
	if got := loadCfg(t, cfg); got.Telemetry != "off" {
		t.Fatalf("config %+v", got)
	}
}

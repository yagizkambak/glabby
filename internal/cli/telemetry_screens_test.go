package cli

import (
	"reflect"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/telemetry"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/views/joblog"
	"gitlab.com/yagizkambak/glabby/internal/ui/views/newpipeline"
	"gitlab.com/yagizkambak/glabby/internal/ui/views/pipeline"
)

// The screens opened from another one are not modules, so the module test does
// not cover their public names.
func TestScreensOpenedFromAnotherScreenAreCounted(t *testing.T) {
	rec := &screenRecorder{}
	deps := ui.Deps{Telemetry: rec, Project: "g/p"}
	first := ui.Module{Name: "pipelines", New: func(d ui.Deps) ui.View { return pipeline.New(d, "g/p", 1) }}
	sh := ui.NewShell(deps, []ui.Module{first}, "pipelines", nil)
	sh.Update(ui.PushMsg{View: joblog.New(deps, "g/p", 1, "build")})
	sh.Update(ui.PushMsg{View: newpipeline.New(deps, "main")})
	if want := []string{"pipeline", "joblog", "new_pipeline"}; !reflect.DeepEqual(rec.screens, want) {
		t.Fatalf("counted %v, want %v", rec.screens, want)
	}
}

// `telemetry show` filters names the way a flush does.
func TestPendingPayloadsHideUnknownScreenNames(t *testing.T) {
	env, dir := testTelemetryEnv(t, "", "")
	day := env.now().AddDate(0, 0, -1).Format(dateLayout)
	if err := env.store(dir).Update(func(d *telemetry.Data) {
		d.Days[day] = &telemetry.Counts{Screens: map[string]int{"my_secret_project": 3, "pipelines": 1}}
	}); err != nil {
		t.Fatal(err)
	}
	ps := pendingPayloads(config.Config{}, dir, env)
	if len(ps) != 1 || len(ps[0].Screens) != 1 || ps[0].Screens["pipelines"] != 1 {
		t.Fatalf("payloads %+v", ps)
	}
}

package cli

import (
	"regexp"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/views/about"
	"gitlab.com/yagizkambak/glabby/internal/ui/views/contexts"
	"gitlab.com/yagizkambak/glabby/internal/ui/views/environments"
	"gitlab.com/yagizkambak/glabby/internal/ui/views/jobs"
	"gitlab.com/yagizkambak/glabby/internal/ui/views/mergerequests"
	"gitlab.com/yagizkambak/glabby/internal/ui/views/packages"
	"gitlab.com/yagizkambak/glabby/internal/ui/views/pipelines"
	"gitlab.com/yagizkambak/glabby/internal/ui/views/projects"
	ratelimitview "gitlab.com/yagizkambak/glabby/internal/ui/views/ratelimit"
	"gitlab.com/yagizkambak/glabby/internal/ui/views/registry"
	"gitlab.com/yagizkambak/glabby/internal/ui/views/runners"
	"gitlab.com/yagizkambak/glabby/internal/ui/views/schedules"
	"gitlab.com/yagizkambak/glabby/internal/ui/views/themes"
)

type screenRecorder struct{ screens, actions []string }

func (r *screenRecorder) Screen(n string) { r.screens = append(r.screens, n) }
func (r *screenRecorder) Action(n string) { r.actions = append(r.actions, n) }

// realModules is the list runTUI hands to the shell.
func realModules() []ui.Module {
	return []ui.Module{
		pipelines.Module(), jobs.Module(), schedules.Module(), projects.Module(), contexts.Module(),
		mergerequests.Module(), environments.Module(), packages.Module(), registry.Module(),
		runners.Module(), themes.Module(), ratelimitview.Module(), about.Module(),
	}
}

// screenOf opens module m as the first screen and returns what was counted.
func screenOf(t *testing.T, m ui.Module) []string {
	t.Helper()
	rec := &screenRecorder{}
	ui.NewShell(ui.Deps{Telemetry: rec, Project: "grp/proj"}, []ui.Module{m}, m.Name, nil)
	return rec.screens
}

// TestEveryModuleCountsExactlyOneValidScreen opens every real module and
// checks the counted key is one key that fits the contract's pattern, and that
// no two modules share it (two views would be merged into one number).
func TestEveryModuleCountsExactlyOneValidScreen(t *testing.T) {
	valid := regexp.MustCompile(`^[a-z_]{1,32}$`)
	seen := map[string]string{}
	for _, m := range realModules() {
		got := screenOf(t, m)
		if len(got) != 1 {
			t.Errorf("module %q counted %v, want exactly one screen", m.Name, got)
			continue
		}
		if !valid.MatchString(got[0]) {
			t.Errorf("module %q counted %q, which breaks the contract key pattern", m.Name, got[0])
		}
		if prev, dup := seen[got[0]]; dup {
			t.Errorf("modules %q and %q both count %q", prev, m.Name, got[0])
		}
		seen[got[0]] = m.Name
	}
}

// TestScreenKeysAreModuleNames pins the contract: "screens keys are
// module names (ui.Module.Name)".
func TestScreenKeysAreModuleNames(t *testing.T) {
	for _, m := range realModules() {
		if got := screenOf(t, m); len(got) != 1 || got[0] != m.Name {
			t.Errorf("module %q counted %v", m.Name, got)
		}
	}
}

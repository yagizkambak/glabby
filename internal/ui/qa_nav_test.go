package ui_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/download"
	"gitlab.com/yagizkambak/glabby/internal/gitlab"
	"gitlab.com/yagizkambak/glabby/internal/gitlab/gitlabtest"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
	"gitlab.com/yagizkambak/glabby/internal/ui/views/jobs"
	"gitlab.com/yagizkambak/glabby/internal/ui/views/packages"
	"gitlab.com/yagizkambak/glabby/internal/ui/views/registry"
)

// drainCmd runs c (a batch is unpacked) and feeds every result to s.
func drainCmd(s *ui.Shell, c tea.Cmd) {
	if c == nil {
		return
	}
	msg := c()
	if b, ok := msg.(tea.BatchMsg); ok {
		for _, k := range b {
			drainCmd(s, k)
		}
		return
	}
	s.Update(msg)
}

func palette(s *ui.Shell, cmd string) tea.Cmd {
	s.Update(uitest.Key(":"))
	for _, r := range cmd {
		s.Update(uitest.Key(string(r)))
	}
	_, c := s.Update(uitest.Key("enter"))
	return c
}

// QA: packages page and registry page still in flight when the user moves
// through the palette (packages -> registry -> jobs -> packages). The late
// answers must not draw, push or toast; the stack stays one deep.
func TestQAPaletteMovesWithPagesInFlight(t *testing.T) {
	gate := make(chan struct{})
	fake := &gitlabtest.Fake{
		ListPackagesFn: func(_ context.Context, _ model.Scope, _ gitlab.ListPackagesOptions) (model.Page[model.Package], error) {
			<-gate
			return model.Page[model.Package]{Items: []model.Package{{ID: "gid://gitlab/Packages::Package/1", Name: "LATE-PKG", Version: "1.0.0", Type: "generic"}}, Total: 1}, nil
		},
		ListImageRepositoriesFn: func(context.Context, model.Scope, string, string) (model.Page[model.ImageRepository], error) {
			<-gate
			return model.Page[model.ImageRepository]{Items: []model.ImageRepository{{ID: "gid://gitlab/ContainerRepository/1", Name: "LATE-REPO", Location: "registry.example.com/g/p/late"}}}, nil
		},
	}
	deps := ui.Deps{
		Client: fake, Context: config.Context{Name: "work", Host: "gitlab.com"}, Project: "g/p", CanWrite: true,
		Downloads: download.New(t.TempDir(), true, 1<<20),
	}
	mods := []ui.Module{packages.Module(), registry.Module(), jobs.Module()}
	s := ui.NewShell(deps, mods, "packages", nil, ui.WithBell(nil))
	s.Update(tea.WindowSizeMsg{Width: 80, Height: 24})

	var cmds []tea.Cmd
	cmds = append(cmds, s.Init(), palette(s, "registry"), palette(s, "jobs"), palette(s, "packages"), palette(s, "registry"))
	results := make(chan tea.Msg, 64)
	var wg sync.WaitGroup
	var spawn func(c tea.Cmd)
	spawn = func(c tea.Cmd) {
		if c == nil {
			return
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			msg := c()
			if b, ok := msg.(tea.BatchMsg); ok {
				for _, k := range b {
					spawn(k)
				}
				return
			}
			results <- msg
		}()
	}
	for _, c := range cmds {
		spawn(c)
	}
	close(gate)
	wg.Wait()
	close(results)
	for m := range results {
		s.Update(m)
	}
	out := uitest.Strip(s.View())
	if strings.Contains(out, "LATE-PKG") {
		t.Fatalf("a packages page of a closed view drew in the registry view:\n%s", out)
	}
	if !strings.Contains(out, "LATE-REPO") && !strings.Contains(out, "late") {
		t.Fatalf("the registry view never got its own page:\n%s", out)
	}
}

// A tags request is still running when the project changes: the stack is
// replaced, the late tags never reach the new view, and the new project's
// registry shows its own rows with registry_host (port and prefix) applied.
func TestQATagsInFlightProjectSwitchAndRegistryHost(t *testing.T) {
	gate := make(chan struct{})
	repo := func(name string) model.ImageRepository {
		return model.ImageRepository{ID: "gid://gitlab/ContainerRepository/1", Name: name, Location: "registry.gitlab.com/g/" + name, Tags: 1}
	}
	fake := &gitlabtest.Fake{
		ListImageRepositoriesFn: func(_ context.Context, s model.Scope, _, _ string) (model.Page[model.ImageRepository], error) {
			return model.Page[model.ImageRepository]{Items: []model.ImageRepository{repo(strings.ReplaceAll(s.Path, "/", "-"))}}, nil
		},
		ListImageTagsFn: func(context.Context, string, gitlab.ListTagsOptions) (model.Page[model.ImageTag], error) {
			<-gate
			return model.Page[model.ImageTag]{Items: []model.ImageTag{{Name: "LATE-TAG", Size: 1}}}, nil
		},
	}
	deps := ui.Deps{
		Client: fake, Project: "g/old", CanWrite: true, Downloads: download.New(t.TempDir(), true, 1<<20),
		Context: config.Context{Name: "work", Host: "gitlab.com", RegistryHost: "reg.corp.example:5050/mirror"},
	}
	s := ui.NewShell(deps, []ui.Module{registry.Module(), packages.Module()}, "registry", nil, ui.WithBell(nil))
	s.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	drainCmd(s, s.Init())
	out := uitest.Strip(s.View())
	if !strings.Contains(out, "reg.corp.example:5050/mirror/g/g-old") || strings.Contains(out, "registry.gitlab.com") {
		t.Fatalf("registry_host not applied through :registry:\n%s", out)
	}
	_, tagsCmd := s.Update(uitest.Key("enter"))
	res := make(chan tea.Msg, 4)
	go func() {
		if tagsCmd != nil {
			res <- tagsCmd()
		}
	}()
	_, sw := s.Update(ui.SwitchProjectMsg{Project: "g/new"})
	drainCmd(s, sw)
	close(gate)
	var late tea.Msg
	select {
	case late = <-res:
	case <-time.After(5 * time.Second):
		t.Fatal("tags request never returned")
	}
	s.Update(late)
	out = uitest.Strip(s.View())
	if strings.Contains(out, "LATE-TAG") || strings.Contains(out, "registry ›") {
		t.Fatalf("late tags of the old project reached the new view:\n%s", out)
	}
	if !strings.Contains(out, "g-new") {
		t.Fatalf("new project's repositories missing:\n%s", out)
	}
	// the same context through :packages keeps its host and shows no registry address
	drainCmd(s, palette(s, "packages"))
	if out = uitest.Strip(s.View()); strings.Contains(out, "reg.corp.example") {
		t.Fatalf("registry_host leaked into :packages:\n%s", out)
	}
}

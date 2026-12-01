package ui

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/gitlab/gitlabtest"
)

func TestShellSwitchContextBadRegistryHost(t *testing.T) {
	work := config.Context{Name: "work", Host: "gitlab.company.com", Project: "grp/proj"}
	bad := config.Context{Name: "bad", Host: "g.example.com", RegistryHost: "$(id)"}
	cfgPath := writeTestConfig(t, work, bad)
	called := false
	conn := func(_ context.Context, _ config.Context) (Deps, error) {
		called = true
		return Deps{}, nil
	}
	s := NewShell(Deps{Client: &gitlabtest.Fake{}, Context: work, Project: work.Project, ConfigPath: cfgPath},
		projectModules(), "pipelines", &fakeSub{}, WithConnector(conn))
	s.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	_, cmd := s.Update(SwitchContextMsg{Name: "bad"})
	s.Update(cmd())
	out := ansi.Strip(s.View())
	if called || s.deps.Context.Name != "work" || !strings.Contains(out, "registry_host") || strings.Contains(out, "$(id)") {
		t.Fatalf("called=%v ctx=%q\n%s", called, s.deps.Context.Name, out)
	}
}

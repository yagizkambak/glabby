package ui

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/download"
	"gitlab.com/yagizkambak/glabby/internal/gitlab/gitlabtest"
)

// QA: celebrate on, December snow and a running download together must
// never overflow the bar, at any width, with or without [ro].
func TestQASnowDownloadWidthSweep(t *testing.T) {
	for _, ro := range []bool{false, true} {
		m := download.New(t.TempDir(), true, 1<<30)
		s, _ := newTestShell(t, gauge)
		s.bell = nil
		s.deps.Experiments = labOn
		s.deps.Downloads = m
		s.deps.CanWrite = !ro
		s.deps.Project = "very-long-group/sub-group/a-really-long-project-name-here"
		release := startDownloadWith(t, m)
		s.Update(CelebrateMsg{Kind: CelebrateDecember})
		for frame := range 3 {
			s.frame = frame
			sweepBar(t, s, ro)
		}
		close(release)
	}
}

func sweepBar(t *testing.T, s *Shell, ro bool) {
	t.Helper()
	for w := 1; w <= 220; w++ {
		s.Update(tea.WindowSizeMsg{Width: w, Height: 24})
		bar := ansi.Strip(s.topBar())
		if got := ansi.StringWidth(bar); got > w {
			t.Fatalf("ro=%v frame=%d width %d: bar is %d wide: %q", ro, s.frame, w, got, bar)
		}
		if w >= 80 && (!strings.Contains(bar, "↓") || !strings.Contains(bar, "⟳")) {
			t.Fatalf("ro=%v width %d: download or poll part lost: %q", ro, w, bar)
		}
	}
}

// A context switch with a download running keeps the one manager: the
// indicator stays and the new view gets the same manager.
func TestQAContextSwitchKeepsRunningDownload(t *testing.T) {
	work := config.Context{Name: "work", Host: "gitlab.company.com", Project: "grp/proj"}
	other := config.Context{Name: "other", Host: "g.example.com", Project: "o/p", RegistryHost: "reg.corp.example:5050/mirror"}
	cfgPath := writeTestConfig(t, work, other)
	m := download.New(t.TempDir(), true, 1<<30)
	conn := func(_ context.Context, c config.Context) (Deps, error) {
		return Deps{Client: &gitlabtest.Fake{}, Context: c, Project: c.Project, Downloads: download.New(t.TempDir(), true, 1)}, nil
	}
	s := NewShell(Deps{Client: &gitlabtest.Fake{}, Context: work, Project: work.Project, ConfigPath: cfgPath, Downloads: m},
		projectModules(), "pipelines", &fakeSub{}, WithConnector(conn))
	s.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	release := startDownloadWith(t, m)
	defer close(release)
	_, cmd := s.Update(SwitchContextMsg{Name: "other"})
	s.Update(cmd())
	if s.deps.Context.Name != "other" {
		t.Fatalf("context = %q", s.deps.Context.Name)
	}
	if s.deps.Downloads != m {
		t.Fatal("context switch replaced the download manager: a running download is orphaned")
	}
	if out := ansi.Strip(s.topBar()); !strings.Contains(out, "↓") {
		t.Fatalf("progress lost after the context switch: %q", out)
	}
	if s.deps.Context.RegistryHost != "reg.corp.example:5050/mirror" {
		t.Fatalf("registry_host lost: %q", s.deps.Context.RegistryHost)
	}
}

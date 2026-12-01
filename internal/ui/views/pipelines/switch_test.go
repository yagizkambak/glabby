package pipelines

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/gitlab"
	"gitlab.com/yagizkambak/glabby/internal/gitlab/gitlabtest"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ui"
)

func TestSwitchProjectDropsOldResults(t *testing.T) {
	fake := &gitlabtest.Fake{ListPipelinesFn: func(_ context.Context, p string, _ gitlab.ListPipelinesOptions) (model.Page[model.Pipeline], error) {
		return model.Page[model.Pipeline]{Items: []model.Pipeline{{ID: 7, Status: model.StatusSuccess, Ref: "main", Title: "from " + p}}}, nil
	}}
	deps := ui.Deps{Client: fake, Context: config.Context{Name: "work", Host: "gitlab.com"}, Project: "old/proj"}
	s := ui.NewShell(deps, []ui.Module{Module()}, "pipelines", nil)
	s.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	// A fetch for the old project is in flight while the user switches.
	jobs := newView(deps, time.Now).Subscriptions()
	if len(jobs) != 1 {
		t.Fatalf("jobs = %d", len(jobs))
	}
	stale, _, err := jobs[0].Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	s.Update(ui.SwitchProjectMsg{Project: "new/proj"})
	s.Update(stale)
	if out := s.View(); strings.Contains(out, "from old/proj") {
		t.Fatalf("old project's results rendered in the new project:\n%s", out)
	}
}

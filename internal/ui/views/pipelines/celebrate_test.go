package pipelines

import (
	"path/filepath"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/gitlab/gitlabtest"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/state"
	"gitlab.com/yagizkambak/glabby/internal/ui"
)

func labView(t *testing.T, on bool) *View {
	t.Helper()
	d := ui.Deps{Client: &gitlabtest.Fake{}, Context: config.Context{Name: "t", Host: "gitlab.com"}, Project: "g/p"}
	if on {
		d.Experiments = map[string]bool{"celebrate": true}
	}
	d.Celebrated = state.NewCelebrated(filepath.Join(t.TempDir(), "celebrated.json"))
	dec := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	return newView(d, func() time.Time { return dec })
}

func feed(v *View, status model.Status) tea.Msg {
	_, cmd := v.Update(LoadedMsg{Key: v.Subscriptions()[0].Key, Items: []model.Pipeline{{ID: 1, IID: 5, Status: status, Ref: "main"}}})
	if cmd == nil {
		return nil
	}
	return cmd()
}

func TestPipelinesListCelebratesTransition(t *testing.T) {
	v := labView(t, true)
	if m := feed(v, model.StatusRunning); m != nil {
		t.Fatalf("first load celebrated: %#v", m)
	}
	m, ok := feed(v, model.StatusSuccess).(ui.CelebrateMsg)
	if !ok || m.Kind != ui.CelebrateDecember || m.Toast != "✓ pipeline #5 passed · merry christmas" {
		t.Fatalf("got %#v", m)
	}
	if m := feed(v, model.StatusSuccess); m != nil {
		t.Fatalf("no transition, got %#v", m)
	}
}

func TestPipelinesListFirstLoadNeverCelebrates(t *testing.T) {
	v := labView(t, true)
	if m := feed(v, model.StatusSuccess); m != nil {
		t.Fatalf("first load: %#v", m)
	}
}

func TestPipelinesListQuietWithoutExperiment(t *testing.T) {
	v := labView(t, false)
	feed(v, model.StatusRunning)
	if m := feed(v, model.StatusSuccess); m != nil {
		t.Fatalf("experiment off: %#v", m)
	}
}

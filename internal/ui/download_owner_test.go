package ui_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/download"
	"gitlab.com/yagizkambak/glabby/internal/gitlab"
	"gitlab.com/yagizkambak/glabby/internal/gitlab/gitlabtest"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/poller"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/filedialog"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

// dialogView is a minimal view around a real artifact dialog.
type dialogView struct {
	deps ui.Deps
	dlg  filedialog.Dialog
}

func (v *dialogView) Init() tea.Cmd { return nil }
func (v *dialogView) Update(msg tea.Msg) (ui.View, tea.Cmd) {
	if v.dlg.Update(msg) {
		return v, nil
	}
	k, ok := msg.(tea.KeyMsg)
	if !ok {
		return v, nil
	}
	if v.dlg.Active() {
		return v, v.dlg.Key(k)
	}
	return v, v.dlg.Open(v.deps, filedialog.Artifacts(v.deps, filedialog.Target{Project: "g/app", JobName: "package", JobID: 7}))
}
func (v *dialogView) View(_, _ int) string        { return "" }
func (v *dialogView) Title() string               { return "dlg" }
func (v *dialogView) Hints() []ui.Hint            { return nil }
func (v *dialogView) Subscriptions() []poller.Job { return nil }
func (v *dialogView) CapturingInput() bool        { return v.dlg.Active() }

// A download started in a view still reports its result after that view is
// gone.
func TestDownloadToastAfterOwnerPopped(t *testing.T) {
	dir := t.TempDir()
	art := model.Artifact{Name: "artifacts.zip", Type: "archive", Size: 3}
	deps := ui.Deps{
		Context:   config.Context{Name: "t", Host: "gitlab.com"},
		Project:   "g/app",
		Downloads: download.New(dir, true, 1<<20),
		Client: &gitlabtest.Fake{
			ListJobArtifactsFn: func(context.Context, string, int) ([]model.Artifact, error) { return []model.Artifact{art}, nil },
			DownloadArtifactFn: func(context.Context, string, int, model.Artifact, int64) (gitlab.ArtifactStream, error) {
				return gitlab.ArtifactStream{Body: io.NopCloser(strings.NewReader("zip")), Size: 3}, nil
			},
		},
	}
	root := ui.Module{Name: "root", New: func(d ui.Deps) ui.View { return &dialogView{deps: d} }}
	s := ui.NewShell(deps, []ui.Module{root}, "root", nil, ui.WithBell(nil))
	s.Update(tea.WindowSizeMsg{Width: 200, Height: 30})
	s.Update(ui.PushMsg{View: &dialogView{deps: deps}})

	_, list := s.Update(uitest.Key("d"))
	s.Update(list())
	_, run := s.Update(uitest.Key("enter"))
	if run == nil {
		t.Fatal("enter did not start the download")
	}
	s.Update(ui.PopMsg{})
	s.Update(run())

	if out := uitest.Strip(s.View()); !strings.Contains(out, "saved ") || !strings.Contains(out, "app-package-7.zip") {
		t.Fatalf("no toast after the owner was popped:\n%s", out)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "app-package-7.zip")); err != nil || string(b) != "zip" {
		t.Fatalf("file = %q, %v", b, err)
	}
}

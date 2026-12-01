package ui

import (
	"os"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/download"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/state"
)

func TestCelebratedStateTouchedOnlyInsideCmd(t *testing.T) {
	path := noFile(t)
	d := Deps{Experiments: labOn, Celebrated: state.NewCelebrated(path)}
	finished := d.PipelineFinished(dec15, 1, model.StatusSuccess)
	passed := d.PipelinePassed(dec15, 2)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("state file touched before the command ran (that is Update): %v", err)
	}
	if _, ok := finished().(CelebrateMsg); !ok {
		t.Fatal("finish command did not celebrate")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("state file not written by the command: %v", err)
	}
	if passed() != nil {
		t.Fatal("the day was claimed twice")
	}
}

func TestRefusedProductionCelebrationHasNoToast(t *testing.T) {
	spy := &spyCelebrator{d: 3 * time.Second}
	s, _ := labShell(t, spy, labOn)
	clock := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	s.celeb.now = func() time.Time { return clock }
	s.Update(CelebrateMsg{Kind: CelebrateProduction, Name: "production", Toast: "✓ production deployed a"})
	if s.toast != "✓ production deployed a" {
		t.Fatalf("toast = %q", s.toast)
	}
	s.frame, s.toast = 31, ""
	clock = clock.Add(time.Minute)
	s.Update(CelebrateMsg{Kind: CelebrateProduction, Name: "production", Toast: "✓ production deployed b"})
	if s.toast != "" {
		t.Fatalf("a refused production celebration toasted %q", s.toast)
	}
}

func TestSnowDroppedBeforeDownload(t *testing.T) {
	m := download.New(t.TempDir(), true, 1<<30)
	s, _ := labShell(t, &spyCelebrator{d: time.Minute}, labOn)
	s.deps.Downloads = m
	s.deps.Context.Host, s.deps.Project = "", "p" // a short left side: snow fits where the download needs more
	release := startDownloadWith(t, m)
	defer close(release)
	s.Update(CelebrateMsg{Kind: CelebrateDecember})
	s.frame = 1
	dropped := false
	for w := 60; w <= 200; w++ {
		s.Update(tea.WindowSizeMsg{Width: w, Height: 30})
		with := ansi.Strip(s.topBar())
		s.celeb.until = 0
		without := ansi.Strip(s.topBar())
		s.celeb.until = 1000
		if strings.Contains(without, "↓") && !strings.Contains(with, "↓") {
			t.Fatalf("%d cols: snow pushed the download out: %q", w, with)
		}
		// The snow may only appear when the left side keeps all it had without it.
		if i, j := strings.Index(without, "↓"), strings.Index(with, "↓"); i >= 0 && j >= 0 && strings.Contains(with, "❄") && strings.TrimRight(without[:i], " ") != strings.TrimRight(with[:j], " ") {
			t.Fatalf("%d cols: snow squeezed the left side: %q vs %q", w, with, without)
		}
		dropped = dropped || (strings.Contains(without, "↓") && !strings.Contains(with, "❄"))
	}
	if !dropped {
		t.Fatal("no width exercised the tight case")
	}
}

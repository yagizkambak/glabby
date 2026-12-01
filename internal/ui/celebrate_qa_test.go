package ui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/state"
)

// The window is decided in the zone of now, not in UTC.
func TestDecemberWindowUsesLocalZone(t *testing.T) {
	plus3 := time.FixedZone("plus3", 3*3600)
	minus8 := time.FixedZone("minus8", -8*3600)
	for _, c := range []struct {
		name string
		at   time.Time
		want bool
	}{
		{"14 Dec 23:59 +3", time.Date(2026, 12, 14, 23, 59, 0, 0, plus3), false},
		{"15 Dec 00:00 +3 (14 Dec 21:00 UTC)", time.Date(2026, 12, 15, 0, 0, 0, 0, plus3), true},
		{"31 Dec 23:59 -8 (1 Jan UTC)", time.Date(2026, 12, 31, 23, 59, 0, 0, minus8), true},
		{"1 Jan 00:00 +3 (31 Dec 21:00 UTC)", time.Date(2027, 1, 1, 0, 0, 0, 0, plus3), false},
		{"14 Dec 23:59 -8", time.Date(2026, 12, 14, 23, 59, 0, 0, minus8), false},
	} {
		d := Deps{Experiments: labOn, Celebrated: state.NewCelebrated(noFile(t))}
		_, got := d.PipelineFinished(c.at, 1, model.StatusSuccess)().(CelebrateMsg)
		if got != c.want {
			t.Errorf("%s: celebrate = %v, want %v", c.name, got, c.want)
		}
	}
}

// Success, failure, success again: the second success is a new deployment
// state and celebrates, but the shell's 10 minute limit still applies.
func TestProductionSuccessFailedSuccessRespectsLimit(t *testing.T) {
	d := Deps{Experiments: labOn}
	ok, bad := []model.Environment{env("production", "production", 1, "success")}, []model.Environment{env("production", "production", 1, "failed")}
	if d.ProductionCelebration(ok, bad) != nil {
		t.Fatal("a failure celebrated")
	}
	cmd := d.ProductionCelebration(bad, ok)
	if cmd == nil {
		t.Fatal("failed -> success must be a transition")
	}
	spy := &spyCelebrator{d: time.Second}
	s, _ := labShell(t, spy, labOn)
	clock := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	s.celeb.now = func() time.Time { return clock }
	s.Update(cmd())
	s.frame = 50
	clock = clock.Add(9 * time.Minute)
	s.Update(cmd())
	if len(spy.kinds) != 1 {
		t.Fatalf("within 10 minutes: plays = %v", spy.kinds)
	}
	clock = clock.Add(2 * time.Minute)
	s.Update(cmd())
	if len(spy.kinds) != 2 {
		t.Fatalf("after 10 minutes: plays = %v", spy.kinds)
	}
}

func TestProductionToastRefIsSanitised(t *testing.T) {
	d := Deps{Experiments: labOn}
	hostile := "ma\x1b]0;pwn\x07in\u202e\x1b[2J"
	prev := env("production", "production", 1, "running")
	cur := env("production", "production", 1, "success")
	cur.Last.Ref = hostile
	m := d.ProductionCelebration([]model.Environment{prev}, []model.Environment{cur})().(CelebrateMsg)
	for _, bad := range []string{"\x1b", "\x07", "\u202e"} {
		if strings.Contains(m.Toast, bad) {
			t.Fatalf("toast carries %q: %q", bad, m.Toast)
		}
	}
}

// Dropping the snow must leave every other part of the bar where it was.
func TestSnowDroppedLeavesBarUntouched(t *testing.T) {
	s, _ := labShell(t, &spyCelebrator{d: time.Second}, labOn)
	s.Update(tea.WindowSizeMsg{Width: 80, Height: 30})
	idle := ansi.Strip(s.topBar())
	s.Update(CelebrateMsg{Kind: CelebrateDecember})
	s.frame = 1
	if got := ansi.Strip(s.topBar()); got != idle {
		t.Fatalf("snow dropped but the bar moved:\n%q\n%q", got, idle)
	}
	// Wide: the part right of the snow keeps its place.
	s.Update(tea.WindowSizeMsg{Width: 200, Height: 30})
	wide := ansi.Strip(s.topBar())
	s.celeb.until = 0
	plain := ansi.Strip(s.topBar())
	if ansi.StringWidth(wide) != ansi.StringWidth(plain) || !strings.HasSuffix(wide, plain[strings.Index(plain, "⟳"):]) {
		t.Fatalf("snow shifted the right side:\n%q\n%q", wide, plain)
	}
}

// Both kinds at the same moment: one plays, the other only toasts.
func TestProductionAndDecemberSameMoment(t *testing.T) {
	spy := &spyCelebrator{d: time.Second}
	s, _ := labShell(t, spy, labOn)
	s.Update(CelebrateMsg{Kind: CelebrateProduction, Name: "production", Toast: "✓ production deployed main"})
	s.Update(CelebrateMsg{Kind: CelebrateDecember, Toast: "✓ pipeline #1 passed · merry christmas"})
	if len(spy.kinds) != 1 || spy.kinds[0] != CelebrateProduction {
		t.Fatalf("plays = %v", spy.kinds)
	}
	if strings.Contains(ansi.Strip(s.topBar()), "❄") {
		t.Fatal("snow drawn while the production celebration runs")
	}
}

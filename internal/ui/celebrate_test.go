package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ratelimit"
	"gitlab.com/yagizkambak/glabby/internal/state"
)

type spyCelebrator struct {
	kinds []CelebrateKind
	d     time.Duration
}

func (s *spyCelebrator) Play(k CelebrateKind) (time.Duration, bool) {
	s.kinds = append(s.kinds, k)
	return s.d, true
}

var (
	labOn  = map[string]bool{"celebrate": true}
	dec15  = time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	gauge  = ratelimit.Stats{Observed: true, Limit: 2000, Remaining: 2000}
	noFile = func(t *testing.T) string { return filepath.Join(t.TempDir(), "app", "celebrated.json") }
)

func labShell(t *testing.T, spy *spyCelebrator, exps map[string]bool) (*Shell, *fakeView) {
	t.Helper()
	s, _ := newTestShell(t, gauge)
	s.bell = nil
	s.deps.Experiments = exps
	if spy != nil {
		s.deps.Celebrator = spy
	}
	return s, s.top().(*fakeView)
}

func TestCelebrateOffWithoutExperiment(t *testing.T) {
	spy := &spyCelebrator{d: 3 * time.Second}
	s, top := labShell(t, spy, nil)
	path := noFile(t)
	s.deps.Celebrated = state.NewCelebrated(path)
	s.Update(CelebrateMsg{Kind: CelebrateDecember, Toast: "✓ pipeline #4 passed · merry christmas"})
	s.Update(CelebrateMsg{Kind: CelebrateProduction, Name: "production", Toast: "✓ production deployed main"})
	for _, m := range top.got {
		if _, glint := m.(GlintMsg); glint {
			t.Fatal("glint without the experiment")
		}
	}
	if len(spy.kinds) != 0 || s.toast != "" {
		t.Fatalf("off: plays=%v toast=%q", spy.kinds, s.toast)
	}
	s.frame = 1
	if strings.Contains(ansi.Strip(s.topBar()), "❄") {
		t.Fatal("snow without the experiment")
	}
	d := s.deps
	msg := d.PipelineFinished(dec15, 4, model.StatusSuccess)()
	if n, ok := msg.(NotifyMsg); !ok || n.Text != "✓ pipeline #4 passed" || !n.OK {
		t.Fatalf("finish msg = %#v, want the normal notice", msg)
	}
	if d.PipelinePassed(dec15, 4) != nil || d.ProductionCelebration(nil, nil) != nil {
		t.Fatal("a trigger fired without the experiment")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("state file written with the experiment off: %v", err)
	}
}

func TestDecemberTrigger(t *testing.T) {
	d := Deps{Experiments: labOn, Celebrated: state.NewCelebrated(noFile(t))}
	day := func(m time.Month, n, h int) time.Time { return time.Date(2026, m, n, h, 0, 0, 0, time.UTC) }
	steps := []struct {
		name string
		at   time.Time
		want bool
	}{
		{"14 Dec", day(time.December, 14, 9), false},
		{"15 Dec", day(time.December, 15, 9), true},
		{"second pipeline same day", day(time.December, 15, 18), false},
		{"next day", day(time.December, 16, 9), true},
		{"31 Dec", day(time.December, 31, 23), true},
		{"1 Jan", day(time.January, 1, 9), false},
	}
	for _, st := range steps {
		msg := d.PipelineFinished(st.at, 7, model.StatusSuccess)()
		cm, got := msg.(CelebrateMsg)
		if got != st.want {
			t.Fatalf("%s: celebrate = %v, want %v (%#v)", st.name, got, st.want, msg)
		}
		if got && (cm.Kind != CelebrateDecember || cm.Toast != "✓ pipeline #7 passed · merry christmas") {
			t.Fatalf("%s: %#v", st.name, cm)
		}
	}
	// A failure never claims the day.
	d = Deps{Experiments: labOn, Celebrated: state.NewCelebrated(noFile(t))}
	if _, ok := d.PipelineFinished(dec15, 8, model.StatusFailed)().(CelebrateMsg); ok {
		t.Fatal("a failed pipeline celebrated")
	}
	if _, ok := d.PipelineFinished(dec15, 9, model.StatusSuccess)().(CelebrateMsg); !ok {
		t.Fatal("the failure used up the day")
	}
	// List path.
	d = Deps{Experiments: labOn, Celebrated: state.NewCelebrated(noFile(t))}
	passed := func(iid int) bool { cmd := d.PipelinePassed(dec15, iid); return cmd != nil && cmd() != nil }
	if !passed(3) || passed(4) {
		t.Fatal("list trigger must fire once per day")
	}
	// Without a state file there is silence.
	if (Deps{Experiments: labOn}).PipelinePassed(dec15, 3) != nil {
		t.Fatal("no tracker must mean no celebration")
	}
}

func TestNewlyPassed(t *testing.T) {
	prev := []model.Pipeline{{ID: 1, IID: 11, Status: model.StatusRunning}, {ID: 2, IID: 12, Status: model.StatusSuccess}}
	cur := []model.Pipeline{{ID: 3, IID: 13, Status: model.StatusSuccess}, {ID: 1, IID: 11, Status: model.StatusSuccess}, {ID: 2, IID: 12, Status: model.StatusSuccess}}
	if iid, ok := NewlyPassed(prev, cur); !ok || iid != 11 {
		t.Fatalf("NewlyPassed = %d, %v (a pipeline never seen unfinished must not count)", iid, ok)
	}
	if _, ok := NewlyPassed(prev, prev); ok {
		t.Fatal("no transition")
	}
}

func env(name, tier string, id int, status string) model.Environment {
	return model.Environment{Name: name, Tier: tier, Last: &model.Deployment{ID: id, Status: status, Ref: "main"}}
}

func TestProductionTrigger(t *testing.T) {
	d := Deps{Experiments: labOn}
	cases := []struct {
		name      string
		prev, cur []model.Environment
		want      bool
	}{
		{"same deployment turns success", []model.Environment{env("production", "production", 1, "running")}, []model.Environment{env("production", "production", 1, "success")}, true},
		{"new deployment already success", []model.Environment{env("production", "production", 1, "success")}, []model.Environment{env("production", "production", 2, "success")}, true},
		{"already success", []model.Environment{env("production", "production", 1, "success")}, []model.Environment{env("production", "production", 1, "success")}, false},
		{"staging", []model.Environment{env("staging", "staging", 1, "running")}, []model.Environment{env("staging", "staging", 1, "success")}, false},
		{"failed", []model.Environment{env("production", "production", 1, "running")}, []model.Environment{env("production", "production", 1, "failed")}, false},
		{"no baseline", nil, []model.Environment{env("production", "production", 1, "success")}, false},
	}
	for _, c := range cases {
		cmd := d.ProductionCelebration(c.prev, c.cur)
		if (cmd != nil) != c.want {
			t.Fatalf("%s: cmd = %v, want %v", c.name, cmd != nil, c.want)
		}
		if cmd == nil {
			continue
		}
		m := cmd().(CelebrateMsg)
		if m.Kind != CelebrateProduction || m.Name != "production" || m.Toast != "✓ production deployed main" {
			t.Fatalf("%s: %#v", c.name, m)
		}
	}
}

func TestCelebrateRateLimit(t *testing.T) {
	spy := &spyCelebrator{d: 3 * time.Second} // 30 ticks
	s, top := labShell(t, spy, labOn)
	clock := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	s.celeb.now = func() time.Time { return clock }
	send := func(k CelebrateKind) {
		s.Update(CelebrateMsg{Kind: k, Name: "production", Toast: "✓ toast"})
	}
	send(CelebrateProduction)
	if len(spy.kinds) != 1 || s.toast == "" {
		t.Fatalf("first: plays=%v toast=%q", spy.kinds, s.toast)
	}
	if g, ok := top.got[len(top.got)-1].(GlintMsg); !ok || g.Name != "production" || g.Frames != 30 {
		t.Fatalf("glint = %#v", top.got)
	}
	send(CelebrateDecember) // one at a time: refused while the first runs
	if len(spy.kinds) != 1 {
		t.Fatalf("a second celebration started while one runs: %v", spy.kinds)
	}
	s.frame = 31
	clock = clock.Add(time.Minute)
	s.toast = ""
	send(CelebrateProduction) // under 10 minutes
	if len(spy.kinds) != 1 || s.toast != "" {
		t.Fatalf("limit: plays=%v toast=%q (a refused production celebration is silent)", spy.kinds, s.toast)
	}
	send(CelebrateDecember) // other kind, nothing running
	if len(spy.kinds) != 2 || spy.kinds[1] != CelebrateDecember {
		t.Fatalf("december: %v", spy.kinds)
	}
	s.frame = 100
	clock = clock.Add(celebrateGap)
	send(CelebrateProduction)
	if len(spy.kinds) != 3 {
		t.Fatalf("after 10 minutes: %v", spy.kinds)
	}
}

func TestCelebrateWithoutCelebratorIsVisualOnly(t *testing.T) {
	s, _ := labShell(t, nil, labOn)
	s.Update(CelebrateMsg{Kind: CelebrateDecember, Toast: "✓ t"})
	if want := int((MelodyFor(CelebrateDecember).Duration() + tickEvery - 1) / tickEvery); s.celeb.until != want {
		t.Fatalf("visual lasts until %d, want %d", s.celeb.until, want)
	}
}

func TestSnowFrames(t *testing.T) {
	if got, want := SnowCells(0), "❄      ·   ❄"; got != want {
		t.Fatalf("frame 0 = %q, want %q", got, want)
	}
	if got, want := SnowCells(1), "   ❄      · "; got != want {
		t.Fatalf("frame 1 = %q, want %q", got, want)
	}
	s, _ := labShell(t, &spyCelebrator{d: time.Second}, labOn)
	s.Update(CelebrateMsg{Kind: CelebrateDecember})
	s.frame = 1
	bar := ansi.Strip(s.topBar())
	i, j := strings.Index(bar, SnowCells(1)), strings.Index(bar, "⟳")
	if i < 0 || j < i || ansi.StringWidth(bar) > 120 {
		t.Fatalf("snow not left of the poll indicator: %q", bar)
	}
	// Past the end of the melody the snow is gone.
	s.frame = s.celeb.until
	if strings.Contains(ansi.Strip(s.topBar()), "❄") {
		t.Fatal("snow after the melody ended")
	}
	// At 80 columns the bar does not fit and the snow is dropped.
	s.frame = 1
	s.Update(tea.WindowSizeMsg{Width: 80, Height: 30})
	narrow := ansi.Strip(s.topBar())
	if strings.ContainsAny(narrow, "❄·") || ansi.StringWidth(narrow) > 80 {
		t.Fatalf("snow at 80 columns: %q", narrow)
	}
}

func TestGlintFrames(t *testing.T) {
	// A name of 4 cells: period 18, centre runs from -7 to 10.
	for _, c := range []struct{ f, lo, hi int }{
		{0, 0, 0}, {3, 0, 0}, {4, 0, 1}, {7, 0, 4}, {9, 0, 4}, {13, 3, 4}, {14, 0, 0}, {17, 0, 0}, {18, 0, 0}, {25, 0, 4},
	} {
		if lo, hi := GlintSpan(4, c.f); lo != c.lo || hi != c.hi {
			t.Errorf("GlintSpan(4, %d) = [%d,%d), want [%d,%d)", c.f, lo, hi, c.lo, c.hi)
		}
	}
	if lo, hi := GlintSpan(10, 10); lo != 0 || hi != 7 {
		t.Errorf("a long name: [%d,%d), want a 7 cell band", lo, hi)
	}
}

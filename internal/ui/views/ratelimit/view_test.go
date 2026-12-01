package ratelimitview

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/muesli/termenv"

	"github.com/charmbracelet/lipgloss"

	"gitlab.com/yagizkambak/glabby/internal/gitlab/gitlabtest"
	"gitlab.com/yagizkambak/glabby/internal/poller"
	"gitlab.com/yagizkambak/glabby/internal/ratelimit"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

var t0 = time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

type fixture struct {
	fake *gitlabtest.Fake
	hist *ratelimit.History
	jobs []poller.JobInfo
	view *View
}

func newFixture(t *testing.T, stats ratelimit.Stats) *fixture {
	t.Helper()
	t.Cleanup(func() { _ = theme.Apply("") })
	_ = theme.Apply("")
	f := &fixture{fake: &gitlabtest.Fake{Stats: stats}, hist: &ratelimit.History{Now: func() time.Time { return t0 }}}
	f.jobs = []poller.JobInfo{
		{Key: "ctx#1:pipelines:group/app:20", Base: 5 * time.Second, Effective: 10 * time.Second, LastRun: t0.Add(-3 * time.Second), CallsPerMin: 6, Active: true},
		{Key: "ctx#1:graph:group/app:7", Base: 3 * time.Second, Effective: 3 * time.Second, LastRun: t0.Add(-4 * time.Minute), CallsPerMin: 0, Errors: 2},
	}
	m := Module()
	if m.Name != "ratelimit" || m.Alias != "rl" || m.NeedsProject {
		t.Fatalf("module = %+v", m)
	}
	v := m.New(ui.Deps{Client: f.fake, History: f.hist, PollerSnapshot: func() []poller.JobInfo { return f.jobs }}).(*View)
	v.now = func() time.Time { return t0 }
	f.view = v
	f.tick(80, 40)
	return f
}

func (f *fixture) tick(w, h int) {
	f.view.Update(ui.ResizeMsg{Width: w, Height: h})
	f.view.Update(ui.TickMsg{})
}

func observed(remaining, limit int) ratelimit.Stats {
	return ratelimit.Stats{Observed: true, Limit: limit, Remaining: remaining, Reset: t0.Add(42 * time.Second)}
}

func TestRateLimitGauge(t *testing.T) {
	f := newFixture(t, observed(1000, 2000))
	out := uitest.Strip(f.view.budgetLine(118))
	if !strings.Contains(out, "1000 / 2000 left in this window") || !strings.Contains(out, "resets in 42s") {
		t.Fatalf("observed: %q", out)
	}
	if got := strings.Count(out, "▰"); got != gaugeCells/2 {
		t.Errorf("filled = %d, want %d", got, gaugeCells/2)
	}
	if got := strings.Count(out, "▰") + strings.Count(out, "▱"); got != gaugeCells {
		t.Errorf("gauge cells = %d, want %d", got, gaugeCells)
	}
	f = newFixture(t, ratelimit.Stats{})
	if out := uitest.Strip(f.view.budgetLine(118)); out != "budget — no rate-limit headers seen yet" {
		t.Fatalf("unobserved: %q", out)
	}
	f = newFixture(t, ratelimit.Stats{Limit: 2000, Remaining: 5})
	if out := uitest.Strip(f.view.budgetLine(118)); out != "budget — window reset, waiting for the next response" {
		t.Fatalf("window reset: %q", out)
	}
}

func TestRateLimitChartScale(t *testing.T) {
	for _, tc := range []struct{ max, want int }{{0, 10}, {1, 10}, {10, 10}, {11, 20}, {95, 100}, {101, 110}} {
		if got := chartScale(tc.max); got != tc.want {
			t.Errorf("chartScale(%d) = %d, want %d", tc.max, got, tc.want)
		}
	}
	grid := chartGrid([]int{0, 5, 10}, 10, chartRows)
	col := func(c int) string {
		var b strings.Builder
		for r := range grid {
			b.WriteRune(grid[r][c])
		}
		return b.String()
	}
	if col(0) != "       " || col(2) != "███████" || col(1) != "   ▄███" {
		t.Errorf("columns %q %q %q", col(0), col(1), col(2))
	}
	if g := chartGrid([]int{1}, 100, chartRows); g[chartRows-1][0] != '▁' {
		t.Errorf("a single request must stay visible, got %q", g[chartRows-1][0])
	}

	f := newFixture(t, observed(1, 2))
	f.hist.Now = func() time.Time { return t0 }
	for range 25 {
		f.hist.RecordRequest()
	}
	f.tick(118, 40)
	out := uitest.Strip(f.view.View(118, 40))
	if !strings.Contains(out, "30 ") || !strings.Contains(out, "60m ago") || !strings.Contains(out, "now") {
		t.Errorf("axis missing:\n%s", out)
	}
}

func TestRateLimitEventsColours(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })
	_ = theme.Apply("")
	render := func(e ratelimit.Event) string { return eventStyle(e).Render("x") }
	fail := lipgloss.NewStyle().Foreground(theme.ColorFail)
	for _, tc := range []struct {
		name string
		e    ratelimit.Event
		want string
	}{
		{"429", ratelimit.Event{Kind: "429"}, fail.Bold(true).Render("x")},
		{"5xx", ratelimit.Event{Kind: "5xx"}, fail.Render("x")},
		{"slow x2", ratelimit.Event{Kind: "slow", Detail: "polling ×2"}, theme.Warn.Render("x")},
		{"slow x4", ratelimit.Event{Kind: "slow", Detail: "polling ×4"}, fail.Render("x")},
		{"slow x8", ratelimit.Event{Kind: "slow", Detail: "polling ×8"}, fail.Render("x")},
		{"normal", ratelimit.Event{Kind: "normal", Detail: "polling ×1"}, theme.OK.Render("x")},
	} {
		if got := render(tc.e); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
	if fail.Bold(true).Render("x") == fail.Render("x") {
		t.Fatal("test cannot tell bold apart")
	}

	f := newFixture(t, observed(1000, 2000))
	f.hist.RecordEvent("429", "too many requests")
	f.hist.RecordEvent("slow", "polling ×2")
	f.tick(118, 40)
	out := uitest.Strip(f.view.View(118, 40))
	if i, j := strings.Index(out, "slow"), strings.Index(out, "429"); i < 0 || j < 0 || i > j {
		t.Fatalf("events missing or not newest first:\n%s", out)
	}
	if !strings.Contains(out, "12:00:00") || !strings.Contains(out, resetNote) {
		t.Errorf("event row or note missing:\n%s", out)
	}
}

// subsFixture renders the subscriptions table once at 118x40.
func subsFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t, observed(1900, 2000))
	f.tick(118, 40)
	return f
}

func TestRateLimitSubscriptionsTableContent(t *testing.T) {
	out := uitest.Strip(subsFixture(t).view.View(118, 40))
	for _, want := range []string{"SUBSCRIPTION", "CALLS/MIN", "pipelines:group/app:20", "● polling", "○ hidden view", "3s ago", "4m ago", "▌"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "ctx#") {
		t.Errorf("fence leaked:\n%s", out)
	}
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "graph:group/app:7") && strings.Fields(l)[1] != "graph" {
			t.Errorf("VIEW = %q in %q", strings.Fields(l)[1], l)
		}
	}
	if viewName("ctx#12:trace:g/a:5") != "trace" || viewName("plain") != "plain" {
		t.Error("viewName must strip the fence and keep the prefix")
	}
}

func TestRateLimitSubscriptionsTableStyledCells(t *testing.T) {
	f := subsFixture(t)
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })
	raw := f.view.View(118, 40)
	for _, want := range []string{
		failStyle().Render("2"), theme.Accent2.Render("graph"), theme.Dim.Render("○ hidden view"),
	} {
		if !strings.Contains(raw, want) {
			t.Errorf("styled cell %q missing", want)
		}
	}
}

func TestRateLimitSubscriptionsTableKeys(t *testing.T) {
	f := subsFixture(t)
	// j moves, enter names the owner and does nothing else.
	_, cmd := f.view.Update(uitest.Key("j"))
	if cmd != nil || f.view.sel != 1 {
		t.Fatalf("sel = %d cmd=%v", f.view.sel, cmd)
	}
	_, cmd = f.view.Update(uitest.Key("enter"))
	raise, ok := cmd().(ui.RaiseMsg)
	if !ok || raise.Key != "ctx#1:graph:group/app:7" {
		t.Fatalf("enter -> %#v", raise)
	}
	f.view.Update(uitest.Key("j"))
	if f.view.sel != 1 {
		t.Errorf("sel must stop at the last row, got %d", f.view.sel)
	}
}

func TestRateLimitViewNoCalls(t *testing.T) {
	f := newFixture(t, observed(100, 2000))
	f.hist.RecordRequest()
	for _, k := range []tea.KeyMsg{
		uitest.Key("j"), uitest.Key("k"), uitest.Key("enter"),
	} {
		_, cmd := f.view.Update(k)
		if cmd != nil {
			cmd()
		}
		f.view.Update(ui.TickMsg{})
		f.view.View(118, 40)
		f.view.Summary(40)
	}
	if calls := f.fake.CallNames(); len(calls) != 0 {
		t.Fatalf("the view called the API: %v", calls)
	}
	if subs := f.view.Subscriptions(); len(subs) != 0 {
		t.Fatalf("subscriptions = %d, want 0", len(subs))
	}
}

func TestRateLimitLevelFromStats(t *testing.T) {
	for _, tc := range []struct {
		remaining int
		want      string
	}{{1900, "poll ×1.0 normal"}, {900, "poll ×2 slow"}, {300, "poll ×4 slower"}, {50, "poll ×8 slowest"}} {
		f := newFixture(t, observed(tc.remaining, 2000))
		if got := uitest.Strip(f.view.Summary(40)); got != tc.want {
			t.Errorf("remaining %d: summary %q, want %q", tc.remaining, got, tc.want)
		}
		if !strings.HasPrefix(uitest.Strip(f.view.levelLine(200)), tc.want) {
			t.Errorf("remaining %d: level line %q", tc.remaining, uitest.Strip(f.view.levelLine(200)))
		}
	}
}

func TestRateLimitWidths(t *testing.T) {
	f := newFixture(t, observed(300, 2000))
	for i := range 12 {
		f.hist.RecordEvent("429", "too many requests")
		f.hist.RecordRequest()
		f.jobs = append(f.jobs, poller.JobInfo{Key: poller.Key("ctx#1:trace:g/a:" + string(rune('a'+i))), Base: time.Second, Effective: 2 * time.Second, Active: true})
	}
	f.tick(118, 40)
	for _, w := range []int{1, 2, 3, 68, 80, 94, 95, 118, 200} {
		for _, h := range []int{40, 20, 12, 5, 1} {
			uitest.AssertFits(t, f.view.View(w, h), w, h)
		}
	}
	at80 := uitest.Strip(f.view.View(80, 40))
	if !strings.Contains(at80, "requests / minute") || !strings.Contains(at80, "throttle events") {
		t.Errorf("80 columns must shrink the chart to keep the events box:\n%s", at80)
	}
	at68 := uitest.Strip(f.view.View(68, 40))
	if !strings.Contains(at68, "requests / minute") || strings.Contains(at68, "throttle events") {
		t.Errorf("68 columns must drop the events box:\n%s", at68)
	}
	at200 := uitest.Strip(f.view.View(200, 40))
	if !strings.Contains(at200, "throttle events") || !strings.Contains(at200, "STATE") {
		t.Errorf("200 columns must show everything:\n%s", at200)
	}
	short := uitest.Strip(f.view.View(118, 12))
	if strings.Contains(short, "requests / minute") || !strings.Contains(short, "SUBSCRIPTION") {
		t.Errorf("short terminal must drop the dock and keep the table:\n%s", short)
	}
	// An unobserved budget and an empty process must still render.
	empty := newFixture(t, ratelimit.Stats{})
	empty.jobs = nil
	empty.tick(80, 30)
	uitest.AssertFits(t, empty.view.View(80, 30), 80, 30)
}

func TestRateLimitTheme(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })
	f := newFixture(t, observed(300, 2000))
	f.hist.RecordRequest()
	f.hist.RecordEvent("slow", "polling ×4")
	if err := theme.Apply("tech-innovation"); err != nil {
		t.Fatal(err)
	}
	f.tick(118, 40)
	out := f.view.View(118, 40)
	uitest.AssertFits(t, out, 118, 40)
	if !strings.Contains(out, "\x1b[") || !strings.Contains(uitest.Strip(out), "poll ×4") {
		t.Fatalf("themed render lacks styling or content:\n%s", uitest.Strip(out))
	}
}

func TestRateLimitEventsBoxStripsHostileDetail(t *testing.T) {
	f := newFixture(t, observed(50, 100))
	f.hist.RecordEvent("5xx", "503 x\x1b]52;c;cHduZWQ=\x07\x1b[2J")
	f.tick(80, 40)
	out := f.view.View(80, 40)
	if strings.Contains(out, "]52") || strings.Contains(out, "[2J") {
		t.Fatalf("hostile escape reached the view: %q", out)
	}
	if !strings.Contains(uitest.Strip(out), "503 x") {
		t.Fatalf("event detail missing:\n%s", out)
	}
}

// Poller keys hold project paths and context names from local files and flags.
func TestRateLimitKeyTextIsSafe(t *testing.T) {
	k := poller.Key("ctx#12:mrs\u202e:work@g/p\x1b]52;c;ZXZpbA==\x07\x1b[2J\u009b")
	for _, got := range []string{keyText(k), viewName(k)} {
		if strings.ContainsAny(got, "\x1b\x07\u009b\u202e") {
			t.Fatalf("hostile key drawn raw: %q", got)
		}
	}
	f := subsFixture(t)
	for i := range f.view.jobs {
		f.view.jobs[i].Key = k
	}
	out := f.view.View(118, 40)
	if strings.Contains(out, "\x1b]") || strings.ContainsAny(out, "\x07\u009b\u202e") {
		t.Fatalf("hostile key reached the screen: %q", out)
	}
}

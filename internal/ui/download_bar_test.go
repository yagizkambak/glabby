package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/download"
	"gitlab.com/yagizkambak/glabby/internal/gitlab/gitlabtest"
	"gitlab.com/yagizkambak/glabby/internal/ratelimit"
)

func TestDownloadPart(t *testing.T) {
	const mib = 1 << 20
	tests := []struct {
		name  string
		p     download.Progress
		width int
		want  string
	}{
		{"full", download.Progress{Done: 35*mib + mib/10, Total: 84*mib + mib/5}, 118, "↓ ▰▰▰▱▱▱▱▱ 41% 35.1/84.2 MiB"},
		{"narrow", download.Progress{Done: 35 * mib, Total: 84 * mib}, 80, "↓ 41%"},
		{"unknown", download.Progress{Done: 35*mib + mib/10, Total: -1}, 118, "↓ 35.1 MiB"},
		{"zero total", download.Progress{Done: 5, Total: 0}, 118, "↓ 0.0 KiB"},
		{"kib", download.Progress{Done: 512, Total: 2048}, 118, "↓ ▰▰▱▱▱▱▱▱ 25% 0.5/2.0 KiB"},
		{"capped", download.Progress{Done: 100, Total: 100}, 118, "↓ ▰▰▰▰▰▰▰▱ 99% 0.1/0.1 KiB"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ansi.Strip(downloadPart(tc.p, tc.width)); strings.TrimRight(got, " ") != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestTopBarDownload(t *testing.T) {
	m := download.New(t.TempDir(), true, 1<<30)
	s, _ := newTestShell(t, ratelimit.Stats{Observed: true, Limit: 2000, Remaining: 1900})
	s.deps.Downloads = m
	idle := ansi.Strip(s.topBar())
	if strings.Contains(idle, "↓") {
		t.Fatalf("idle bar shows a download: %q", idle)
	}
	release := startDownloadWith(t, m)
	defer close(release)
	for _, w := range []int{80, 100, 118, 200} {
		s.Update(tea.WindowSizeMsg{Width: w, Height: 30})
		bar := ansi.Strip(s.topBar())
		if ansi.StringWidth(bar) > w {
			t.Fatalf("%d cols: bar is %d wide: %q", w, ansi.StringWidth(bar), bar)
		}
		if !strings.Contains(bar, "↓ ") || !strings.Contains(bar, "⟳") {
			t.Fatalf("%d cols: want download and poll: %q", w, bar)
		}
		if (w >= 100) != strings.Contains(bar, "MiB") {
			t.Fatalf("%d cols: size shown wrongly: %q", w, bar)
		}
	}
}

func TestTopBarDownloadDroppedWhenTight(t *testing.T) {
	m := download.New(t.TempDir(), true, 1<<30)
	s, _ := newTestShell(t, ratelimit.Stats{Observed: true, Limit: 2000, Remaining: 1900})
	s.deps.Downloads = m
	release := startDownloadWith(t, m)
	defer close(release)
	s.width = 50
	bar := ansi.Strip(s.topBar())
	if strings.Contains(bar, "↓") || !strings.Contains(bar, "⟳") || ansi.StringWidth(bar) > 50 {
		t.Fatalf("download must be dropped whole, poll kept: %q", bar)
	}
}

func TestContextSwitchKeepsDownloads(t *testing.T) {
	s, _ := newTestShell(t, ratelimit.Stats{})
	m := download.New(t.TempDir(), true, 1<<20)
	s.deps.Downloads = m
	s.onContextSwitched(contextSwitchedMsg{deps: Deps{Client: &gitlabtest.Fake{}, Context: config.Context{Name: "other"}}})
	if s.deps.Downloads != m {
		t.Fatal("Downloads lost on context switch")
	}
}

func TestAboutDebugLogSurvivesContextSwitch(t *testing.T) {
	s, _ := newTestShell(t, ratelimit.Stats{})
	s.deps.DebugLog = "/state/app/debug.log"
	s.onContextSwitched(contextSwitchedMsg{deps: Deps{
		Client: &gitlabtest.Fake{}, Context: config.Context{Name: "other"}, TokenSource: "glab", TokenScope: "read_api", DebugLog: "from-connect",
	}})
	if s.deps.DebugLog != "/state/app/debug.log" {
		t.Fatalf("debug log %q", s.deps.DebugLog)
	}
	// What connect decides per context follows the new context.
	if s.deps.TokenSource != "glab" || s.deps.TokenScope != "read_api" {
		t.Fatalf("token %q %q", s.deps.TokenSource, s.deps.TokenScope)
	}
}

// A long context name must not push the whole project out of the bar while a
// download runs: the host goes first, then the context badge shrinks.
func TestTopBarDownloadKeepsTheProjectStart(t *testing.T) {
	m := download.New(t.TempDir(), true, 1<<30)
	s, _ := newTestShell(t, ratelimit.Stats{Observed: true, Limit: 2000, Remaining: 1900})
	s.deps.Downloads = m
	s.deps.Context.Name = "production-eu-west"
	s.deps.Project = "platform-team/tools/glabby"
	release := startDownloadWith(t, m)
	defer close(release)
	s.Update(tea.WindowSizeMsg{Width: 80, Height: 30})
	bar := ansi.Strip(s.topBar())
	if !strings.Contains(bar, "↓ ") || !strings.Contains(bar, "platform-team/tools/gl") || ansi.StringWidth(bar) > 80 {
		t.Fatalf("project start lost: %q", bar)
	}
	if !strings.Contains(bar, " glabby ") {
		t.Fatalf("the app badge must stay whole: %q", bar)
	}
	// Roomy bars are untouched: host and full context name stay.
	s.Update(tea.WindowSizeMsg{Width: 200, Height: 30})
	if bar = ansi.Strip(s.topBar()); !strings.Contains(bar, "production-eu-west") || !strings.Contains(bar, "gitlab.com") {
		t.Fatalf("a roomy bar lost parts: %q", bar)
	}
}

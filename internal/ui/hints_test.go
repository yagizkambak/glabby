package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/ratelimit"
)

func prioHints() []Hint {
	return []Hint{
		{Key: "j/k", Label: "move"},
		{Key: "/", Label: "search", Prio: 1},
		{Key: "enter", Label: "open", Prio: 2},
		{Key: "g", Label: "graph"},
		{Key: "d", Label: "download", Prio: 2},
		{Key: "r", Label: "retry", Prio: 1},
		{Key: "c", Label: "cancel", Prio: 1},
	}
}

func hintKeys(hs []Hint) string {
	var k []string
	for _, h := range hs {
		k = append(k, h.Key)
	}
	return strings.Join(k, " ")
}

func TestHintsDropByPriority(t *testing.T) {
	got := FitHints(prioHints(), 200)
	if hintKeys(got) != "j/k / enter g d r c : esc :q" {
		t.Fatalf("wide: %s", hintKeys(got))
	}
	// Without ":q" the full bar is 94 cells wide.
	if got := hintKeys(FitHints(prioHints(), 93)); got != "j/k / enter g d r c : esc" {
		t.Fatalf(":q first: %s", got)
	}
	// Next the lowest Prio, rightmost first: g (Prio 0), then j/k, then Prio 1 from the right.
	if got := hintKeys(FitHints(prioHints(), 83)); got != "j/k / enter d r c : esc" {
		t.Fatalf("g next: %s", got)
	}
	if got := hintKeys(FitHints(prioHints(), 74)); got != "/ enter d r c : esc" {
		t.Fatalf("then j/k: %s", got)
	}
	if got := hintKeys(FitHints(prioHints(), 63)); got != "/ enter d r : esc" {
		t.Fatalf("then c: %s", got)
	}
	if got := hintKeys(FitHints(prioHints(), 62)); got != "/ enter d : esc" {
		t.Fatalf("then r: %s", got)
	}
	if got := hintKeys(FitHints(prioHints(), 50)); got != "enter d : esc" {
		t.Fatalf("Prio 2 last: %s", got)
	}
}

func TestHintsNeverCut(t *testing.T) {
	for w := 80; w <= 200; w++ {
		got := FitHints(prioHints(), w)
		if n := barWidth(got); n > w {
			t.Fatalf("width %d: bar is %d wide: %v", w, n, got)
		}
		if !inOrder(got) {
			t.Fatalf("width %d: order changed: %v", w, got)
		}
	}
}

func barWidth(hs []Hint) int {
	n := 1 + hintGap*(len(hs)-1)
	for _, h := range hs {
		n += hintWidth(h)
	}
	return n
}

// inOrder reports whether the view's hints kept their original order.
func inOrder(got []Hint) bool {
	last := -1
	for _, h := range got {
		if h.Key == ":" || h.Key == "esc" || h.Key == ":q" {
			continue
		}
		i := indexOf(prioHints(), h)
		if i <= last {
			return false
		}
		last = i
	}
	return true
}

func indexOf(hs []Hint, h Hint) int {
	for i, x := range hs {
		if x == h {
			return i
		}
	}
	return -1
}

func TestHintsKeepPaletteAndBack(t *testing.T) {
	s, _ := newTestShell(t, ratelimit.Stats{})
	s.top().(*fakeView).hints = prioHints()
	for _, w := range []int{80, 40, 20, 5} {
		s.width = w
		got := ansi.Strip(s.hints())
		if !strings.Contains(got, ": command") || !strings.Contains(got, "esc back") {
			t.Fatalf("width %d: %q", w, got)
		}
	}
	s.width = 120
	if !strings.Contains(ansi.Strip(s.hints()), ":q quit") {
		t.Fatal("wide bar lost :q")
	}
}

func TestSavedToastKeepsFileName(t *testing.T) {
	long := "saved ~/very/long/download/directory/that/does/not/fit/name.zip"
	if got := fitToast(long, 30); got != "saved …/name.zip" {
		t.Fatalf("got %q", got)
	}
	if got := fitToast(long, 200); got != long {
		t.Fatalf("short enough changed: %q", got)
	}
	if got := fitToast("saved ~/x/"+strings.Repeat("n", 60)+".zip", 20); ansi.StringWidth(got) > 20 || !strings.HasSuffix(got, ".zip") || !strings.HasPrefix(got, "saved …") {
		t.Fatalf("long name: %q", got)
	}
	if got := fitToast("download failed: "+strings.Repeat("x", 50), 20); !strings.HasPrefix(got, "download failed") {
		t.Fatalf("other toast touched: %q", got)
	}
}

func TestSavedToastLeavesOtherTextsAlone(t *testing.T) {
	text := "saved as default for a-very-long-context-name"
	if got := fitToast(text, 20); got != text {
		t.Fatalf("got %q", got)
	}
}

func TestHintsDropDisabledFirst(t *testing.T) {
	hs := []Hint{{Key: "x", Label: "enabled"}, {Key: "r", Label: "retry", Disabled: true, Prio: 9}}
	if got := hintKeys(FitHints(hs, 34)); got != "x : esc" {
		t.Fatalf("got %s", got)
	}
}

func TestHintsWideViewHintGoesBeforePalette(t *testing.T) {
	hs := []Hint{{Key: "x", Label: strings.Repeat("l", 60), Prio: 9}}
	if got := hintKeys(FitHints(hs, 40)); got != ": esc" {
		t.Fatalf("got %s", got)
	}
}

// While a view captures the keyboard ":" is typed into it, so the bar must not offer it.
func TestHintsOfACapturingViewOfferNoCommands(t *testing.T) {
	s, _ := newTestShell(t, ratelimit.Stats{})
	v := s.top().(*fakeView)
	v.hints = []Hint{{Key: "enter", Label: "download"}, {Key: "esc", Label: "close"}}
	if got := ansi.Strip(s.hints()); !strings.Contains(got, ": command") || !strings.Contains(got, ":q quit") {
		t.Fatalf("a free view lost the fixed hints: %q", got)
	}
	v.capture = true
	got := ansi.Strip(s.hints())
	if strings.Contains(got, ": command") || strings.Contains(got, ":q") || strings.Contains(got, "esc back") || strings.Count(got, "esc") != 1 || !strings.Contains(got, "enter download") {
		t.Fatalf("capturing view hints: %q", got)
	}
	if keys := hintKeys(fitHints(v.hints, 20, true)); keys != "enter" { // nothing fixed; the view's lowest hint gives way
		t.Fatalf("narrow capturing hints %q", keys)
	}
}

func TestHintsOfACapturingSearchShowEscOnce(t *testing.T) {
	for _, view := range [][]Hint{SearchHints(), ConfirmHints()} {
		got := hintKeys(fitHints(view, 120, true))
		if strings.Count(got, "esc") != 1 || strings.Contains(got, ":") {
			t.Errorf("hints %q", got)
		}
	}
}

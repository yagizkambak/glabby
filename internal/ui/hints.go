package ui

import (
	"strings"

	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

// hintGap separates two hints on the bar.
const hintGap = 2

func hintWidth(h Hint) int { return ansi.StringWidth(h.Key) + 1 + ansi.StringWidth(h.Label) }

// FitHints returns the view's hints that fit into width together with the
// fixed ones. It drops whole hints: ":q quit" first, then the view's disabled
// ones, then by lowest Prio, the rightmost first. ":" and "esc" always stay; order is unchanged.
func FitHints(view []Hint, width int) []Hint { return fitHints(view, width, false) }

// fitHints is FitHints; with captured set the view owns the keyboard, so none
// of the fixed hints is offered: ":" and ":q" would be typed into the view, and
// esc goes to the view too (its own hints say what esc does there).
func fitHints(view []Hint, width int, captured bool) []Hint {
	command, back, quit := Hint{Key: ":", Label: "command"}, Hint{Key: "esc", Label: "back"}, Hint{Key: ":q", Label: "quit"}
	total := 1
	if captured {
		command, back, quit = Hint{}, Hint{}, Hint{}
	} else {
		total += hintWidth(command) + hintGap + hintWidth(back) + hintGap + hintWidth(quit)
	}
	keep := make([]bool, len(view))
	for i, h := range view {
		keep[i] = true
		total += hintWidth(h) + hintGap
	}
	if total > width && quit.Key != "" {
		total -= hintWidth(quit) + hintGap
		quit = Hint{}
	}
	for total > width {
		drop := lowest(view, keep)
		if drop < 0 {
			break
		}
		keep[drop] = false
		total -= hintWidth(view[drop]) + hintGap
	}
	var out []Hint
	for i, h := range view {
		if keep[i] {
			out = append(out, h)
		}
	}
	if command.Key != "" {
		out = append(out, command)
	}
	if back.Key != "" {
		out = append(out, back)
	}
	if quit.Key != "" {
		out = append(out, quit)
	}
	return out
}

// rank is the Prio of h; a disabled hint goes before every enabled one.
func rank(h Hint) int {
	if h.Disabled {
		return -1
	}
	return h.Prio
}

// lowest is the kept hint with the lowest rank, the rightmost among equals; -1 when none is left.
func lowest(view []Hint, keep []bool) int {
	best := -1
	for i, h := range view {
		if keep[i] && (best < 0 || rank(h) <= rank(view[best])) {
			best = i
		}
	}
	return best
}

func (s *Shell) hints() string {
	var view []Hint
	captured := false
	if v := s.top(); v != nil {
		c, ok := v.(InputCapturer)
		view, captured = v.Hints(), ok && c.CapturingInput()
	}
	if s.consent != nil && s.consent.modal != nil { // the question owns the keyboard
		view, captured = nil, true
	}
	var parts []string
	for _, h := range fitHints(view, s.width, captured) {
		keyStyle := theme.Key
		if h.Disabled {
			keyStyle = theme.Dim
		}
		parts = append(parts, keyStyle.Render(h.Key)+" "+theme.Dim.Render(h.Label))
	}
	return " " + strings.Join(parts, strings.Repeat(" ", hintGap))
}

// fitToast shortens a "saved <path>" toast that is wider than max so that the
// file name survives: "saved …/name.zip". Other texts are left to the caller.
func fitToast(text string, limit int) string {
	const head = "saved "
	if ansi.StringWidth(text) <= limit || !strings.HasPrefix(text, head) {
		return text
	}
	i := strings.LastIndexAny(text, `/\`)
	if i < 0 { // not a path, such as "saved as default for work"
		return text
	}
	base := text[i:]
	short := head + "…" + base
	if ansi.StringWidth(short) <= limit {
		return short
	}
	return head + "…" + ansi.TruncateLeft(base, ansi.StringWidth(base)-(limit-ansi.StringWidth(head)-1), "")
}

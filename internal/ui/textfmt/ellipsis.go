package textfmt

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// FitEllipsis is Fit with an ellipsis where it truncates. It pads on the right
// to exactly w display cells and ignores ANSI escape sequences.
func FitEllipsis(s string, w int) string {
	if w <= 0 {
		return ""
	}
	s = ansi.Truncate(s, w, "…")
	return s + strings.Repeat(" ", max(w-ansi.StringWidth(s), 0))
}

// FitRightEllipsis is FitEllipsis aligned right: it pads on the left.
func FitRightEllipsis(s string, w int) string {
	if w <= 0 {
		return ""
	}
	s = ansi.Truncate(s, w, "…")
	return strings.Repeat(" ", max(w-ansi.StringWidth(s), 0)) + s
}

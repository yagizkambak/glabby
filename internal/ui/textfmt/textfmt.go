// Package textfmt provides ANSI-aware text layout, relative time, duration,
// ref formatting and terminal-escape sanitisation helpers shared across the UI.
// It does not import internal/ui so view packages and tests stay cycle-free.
package textfmt

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/textsafe"
)

// SanitizeRow is textsafe.Row: it makes untrusted log text safe for a
// terminal row while keeping SGR colour.
func SanitizeRow(s string, width int) string { return textsafe.Row(s, width) }

const (
	secondsPerHour   = 3600
	secondsPerMinute = 60
	hoursPerDay      = 24
)

// Fit pads or truncates s to exactly w display cells, ignoring ANSI escape
// sequences.
func Fit(s string, w int) string {
	if w <= 0 {
		return ""
	}
	sw := ansi.StringWidth(s)
	if sw > w {
		s = ansi.Truncate(s, w, "")
		sw = ansi.StringWidth(s)
	}
	return s + strings.Repeat(" ", max(0, w-sw))
}

// JoinLR places left and right on one line of width w separated by spaces.
// If they do not fit with at least one space between them, right is dropped and
// left is truncated to w.
func JoinLR(left, right string, w int) string {
	if w <= 0 {
		return ""
	}
	gap := w - ansi.StringWidth(left) - ansi.StringWidth(right)
	if gap < 1 {
		return ansi.Truncate(left, w, "")
	}
	return left + strings.Repeat(" ", gap) + right
}

// Ago formats the elapsed time from t to now as "now", "Nm", "Nh" or "Nd".
// When t is zero it returns zero unchanged. When suffix is true, minute, hour
// and day results receive an " ago" suffix while "now" and zero do not.
func Ago(now, t time.Time, zero string, suffix bool) string {
	if t.IsZero() {
		return zero
	}
	d := now.Sub(t)
	if d < time.Minute {
		return "now"
	}
	out := agoUnits(d)
	if suffix {
		return out + " ago"
	}
	return out
}

// AgoSeconds is the runners-table form: "Ns ago" below one minute (negative
// elapsed time clamps to 0s), then "Nm ago", "Nh ago", "Nd ago". It returns
// zero unchanged when t is zero.
func AgoSeconds(now, t time.Time, zero string) string {
	if t.IsZero() {
		return zero
	}
	d := max(now.Sub(t), 0)
	if d < time.Minute {
		return fmt.Sprintf("%ds ago", int(d.Seconds()))
	}
	return agoUnits(d) + " ago"
}

func agoUnits(d time.Duration) string {
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < hoursPerDay*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/hoursPerDay))
}

// Clock formats d as m:ss or h:mm:ss (when d is at least one hour).
// Non-positive durations return "-".
func Clock(d time.Duration) string {
	if d <= 0 {
		return "-"
	}
	s := int(d.Seconds())
	if s >= secondsPerHour {
		return fmt.Sprintf("%d:%02d:%02d", s/secondsPerHour, s%secondsPerHour/secondsPerMinute, s%secondsPerMinute)
	}
	return fmt.Sprintf("%d:%02d", s/secondsPerMinute, s%secondsPerMinute)
}

// Short formats d as m:ss, clamping negative durations to 0:00.
func Short(d time.Duration) string {
	s := int(max(d, 0).Seconds())
	return fmt.Sprintf("%d:%02d", s/secondsPerMinute, s%secondsPerMinute)
}

// MRRef renders GitLab merge-request refs (refs/merge-requests/<iid>/head|merge|train)
// as !<iid>, returning ref unchanged otherwise.
func MRRef(ref string) string {
	rest, ok := strings.CutPrefix(ref, "refs/merge-requests/")
	if !ok {
		return ref
	}
	iid, _, _ := strings.Cut(rest, "/")
	if iid == "" {
		return ref
	}
	return "!" + iid
}

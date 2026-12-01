package textfmt

import (
	"fmt"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestFitEllipsis(t *testing.T) {
	tests := []struct {
		name  string
		in    string
		w     int
		left  string
		right string
	}{
		{name: "zero width", in: "abc", w: 0, left: "", right: ""},
		{name: "negative width", in: "abc", w: -3, left: "", right: ""},
		{name: "empty input", in: "", w: 3, left: "   ", right: "   "},
		{name: "pads short", in: "ab", w: 5, left: "ab   ", right: "   ab"},
		{name: "exact fit", in: "abcd", w: 4, left: "abcd", right: "abcd"},
		{name: "truncates", in: "abcdef", w: 4, left: "abc…", right: "abc…"},
		{name: "width one", in: "abc", w: 1, left: "…", right: "…"},
		{name: "wide runes fit", in: "日本", w: 4, left: "日本", right: "日本"},
		{name: "wide runes truncate", in: "日本語", w: 5, left: "日本…", right: "日本…"},
		{name: "wide rune leaves a pad cell", in: "日本語", w: 4, left: "日… ", right: " 日…"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := FitEllipsis(tt.in, tt.w); got != tt.left {
				t.Errorf("FitEllipsis(%q, %d) = %q, want %q", tt.in, tt.w, got, tt.left)
			}
			if got := FitRightEllipsis(tt.in, tt.w); got != tt.right {
				t.Errorf("FitRightEllipsis(%q, %d) = %q, want %q", tt.in, tt.w, got, tt.right)
			}
		})
	}
}

func TestFitEllipsisANSI(t *testing.T) {
	const styled = "\x1b[31mhello world\x1b[0m"
	fns := map[string]func(string, int) string{"left": FitEllipsis, "right": FitRightEllipsis}
	for name, fn := range fns {
		for _, w := range []int{4, 11, 15} {
			t.Run(fmt.Sprintf("%s/%d", name, w), func(t *testing.T) {
				if got := ansi.StringWidth(fn(styled, w)); got != w {
					t.Errorf("width = %d, want %d", got, w)
				}
			})
		}
	}
	if got := ansi.Strip(FitEllipsis(styled, 6)); got != "hello…" {
		t.Errorf("stripped = %q, want %q", got, "hello…")
	}
}

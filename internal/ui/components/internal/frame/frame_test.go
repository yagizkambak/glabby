package frame

import (
	"reflect"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestFrameWrap(t *testing.T) {
	tests := []struct {
		name string
		s    string
		maxW int
		want []string
	}{
		{name: "non-positive width", s: "hello", maxW: 0, want: nil},
		{name: "single line fits", s: "hello world", maxW: 20, want: []string{"hello world"}},
		{name: "wraps words", s: "one two three four", maxW: 9, want: []string{"one two", "three", "four"}},
		{name: "preserves blank paragraph", s: "first\n\nsecond", maxW: 20, want: []string{"first", "", "second"}},
		{name: "truncates oversized word", s: "hi supercalifragilistic", maxW: 6, want: []string{"hi", "super…"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := Wrap(tc.s, tc.maxW); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("Wrap(%q, %d) = %#v, want %#v", tc.s, tc.maxW, got, tc.want)
			}
		})
	}
}

func TestFrameBox(t *testing.T) {
	out := Box([]string{"hello", "a very long row that must truncate"}, 16, 1)
	lines := strings.Split(out, "\n")
	if len(lines) != 4 {
		t.Fatalf("got %d lines, want 4:\n%s", len(lines), out)
	}
	for i, l := range lines {
		if w := ansi.StringWidth(l); w != 16 {
			t.Errorf("line %d width = %d, want 16 (%q)", i, w, ansi.Strip(l))
		}
	}
	if !strings.HasPrefix(ansi.Strip(lines[0]), "╭") || !strings.HasSuffix(ansi.Strip(lines[0]), "╮") {
		t.Errorf("top border malformed: %q", ansi.Strip(lines[0]))
	}
	if !strings.HasPrefix(ansi.Strip(lines[3]), "╰") || !strings.HasSuffix(ansi.Strip(lines[3]), "╯") {
		t.Errorf("bottom border malformed: %q", ansi.Strip(lines[3]))
	}
}

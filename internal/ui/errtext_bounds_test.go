package ui

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// clean walks at most maxCleanInput bytes: text behind that many bytes of
// whitespace is out of reach, text just inside is not.
func TestCleanWalksAtMostMaxCleanInput(t *testing.T) {
	if got := clean(strings.Repeat(" ", maxCleanInput) + "TAIL"); got != "" {
		t.Errorf("text past the bound shows: %q", got)
	}
	if got := clean(strings.Repeat(" ", maxCleanInput-4) + "TAIL"); got != "TAIL" {
		t.Errorf("text inside the bound is lost: %q", got)
	}
	// a rune cut by the bound is dropped, not shown as a replacement character
	s := strings.Repeat("a", maxCleanInput-1) + "é" + "tail"
	if got := clean(s); !utf8.ValidString(got) || strings.ContainsRune(got, utf8.RuneError) {
		t.Errorf("invalid text: %q", got)
	}
	// an input of exactly the bound is whole
	if got := clean(strings.Repeat(" ", maxCleanInput-1) + "Z"); got != "Z" {
		t.Errorf("input of exactly the bound: %q", got)
	}
}

package kvbox_test

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/ui/components/kvbox"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

func TestBoxShape(t *testing.T) {
	got := kvbox.Box("name 1.0", []string{kvbox.Row("type", "npm"), "second"}, 30, 5)
	want := []string{
		"┌─ name 1.0 ─────────────────┐",
		"│ type        npm            │",
		"│ second                     │",
		"│                            │",
		"└────────────────────────────┘",
	}
	if len(got) != len(want) {
		t.Fatalf("lines = %d", len(got))
	}
	for i := range want {
		if uitest.Strip(got[i]) != want[i] {
			t.Errorf("line %d = %q, want %q", i, uitest.Strip(got[i]), want[i])
		}
	}
}

func TestBoxFitsEveryWidth(t *testing.T) {
	long := strings.Repeat("界x", 80)
	for w := range 60 {
		for _, line := range kvbox.Box(long, []string{long, long, long}, w, 4) {
			if ansi.StringWidth(line) != w {
				t.Fatalf("width %d: line %q is %d wide", w, line, ansi.StringWidth(line))
			}
		}
	}
}

func TestBoxTooSmallDrawsNothing(t *testing.T) {
	if kvbox.Box("t", nil, kvbox.MinWidth-1, 8) != nil || kvbox.Box("t", nil, 40, 1) != nil {
		t.Error("a box that cannot hold its frame must not be drawn")
	}
}

func TestActions(t *testing.T) {
	got := uitest.Strip(kvbox.Actions([2]string{"y", "copy"}, [2]string{"d", "download"}))
	if got != "y copy   d download" {
		t.Errorf("actions = %q", got)
	}
	if kvbox.Actions() != "" {
		t.Error("no pairs, no row")
	}
}

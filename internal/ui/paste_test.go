package ui

import (
	"strings"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/ratelimit"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

func TestPaletteDropsPastedControls(t *testing.T) {
	s, _ := newTestShell(t, ratelimit.Stats{})
	key(s, runes(":"))
	s.Update(uitest.Paste(uitest.HostilePaste))
	if s.query != "abc d e" {
		t.Fatalf("query = %q, want the paste without control sequences", s.query)
	}
	if out := s.View(); uitest.Dirty(out) {
		t.Fatalf("palette frame carries a control sequence:\n%q", out)
	}
	if out := renderPalette(uitest.HostilePaste, "", nil, nil, 80); uitest.Dirty(strings.Join(out, "\n")) {
		t.Fatalf("renderPalette draws the raw query:\n%q", out)
	}
}

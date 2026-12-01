package chip_test

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/ui/components/chip"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

func TestScope(t *testing.T) {
	if got := uitest.Strip(chip.Scope(false, "shop/api")); strings.TrimSpace(got) != "scope project" {
		t.Errorf("project = %q", got)
	}
	got := uitest.Strip(chip.Scope(true, "shop\x1b[2J"))
	if !strings.Contains(got, "group shop") || strings.ContainsRune(got, 0x1b) {
		t.Errorf("group = %q", got)
	}
}

func TestLegend(t *testing.T) {
	if got := uitest.Strip(chip.Legend([2]string{"S", "scope"}, [2]string{"/", "search"})); got != "S scope  / search" {
		t.Errorf("legend = %q", got)
	}
	if chip.Legend() != "" {
		t.Error("no pairs, no legend")
	}
}

func TestLineLegendNeedsRoom(t *testing.T) {
	chips := []string{chip.Render("a", "b", false)}
	legend := chip.Legend([2]string{"S", "scope"})
	wide := uitest.Strip(chip.Line(chips, legend, 40, 30))
	narrow := uitest.Strip(chip.Line(chips, legend, 30, 30))
	if !strings.HasSuffix(wide, "S scope") || strings.Contains(narrow, "scope") {
		t.Errorf("wide %q narrow %q", wide, narrow)
	}
	if w := ansi.StringWidth(wide); w != 40 {
		t.Errorf("width %d", w)
	}
}

func TestRenderDropsControlsInValue(t *testing.T) {
	got := chip.Render("search", uitest.HostilePaste, true)
	if uitest.Dirty(got) {
		t.Fatalf("chip carries a control sequence: %q", got)
	}
	if !strings.Contains(uitest.Strip(got), "abc d e") {
		t.Fatalf("chip lost the text: %q", got)
	}
}

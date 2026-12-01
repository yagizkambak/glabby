package table

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

func testCols() []Column {
	return []Column{
		{Title: "A", Min: 10, Priority: 10},
		{Title: "B", Min: 10, Max: 14, Flex: 1, Priority: 8},
		{Title: "C", Min: 20, Flex: 3, Priority: 1},
		{Title: "D", Min: 8, Priority: 2},
	}
}

func sum(l Layout, gap int) int {
	total, n := 0, 0
	for _, w := range l.Widths {
		if w > 0 {
			total += w
			n++
		}
	}
	if n > 1 {
		total += gap * (n - 1)
	}
	return total
}

func TestComputeFillsWidth(t *testing.T) {
	for _, w := range []int{60, 80, 104, 200} {
		l := Compute(testCols(), w, 1)
		if got := sum(l, 1); got != w {
			t.Errorf("width %d: sum = %d (%v)", w, got, l.Widths)
		}
	}
}

func TestComputeHidesLowestPriority(t *testing.T) {
	cols := []Column{
		{Title: "STATUS", Min: 12, Priority: 10},
		{Title: "TITLE", Min: 20, Flex: 3, Priority: 1},
		{Title: "SOURCE", Min: 8, Priority: 2},
		{Title: "REF", Min: 10, Flex: 1, Priority: 8},
	}
	// all four need 12+20+8+10+6 = 56; at 40 only TITLE goes.
	l := Compute(cols, 40, 2)
	if l.Widths[1] != 0 || l.Widths[2] == 0 || l.Widths[0] == 0 || l.Widths[3] == 0 {
		t.Fatalf("width 40: %v", l.Widths)
	}
	// 12+8+10+4 = 34 > 30: SOURCE goes next.
	l = Compute(cols, 30, 2)
	if l.Widths[1] != 0 || l.Widths[2] != 0 || l.Widths[0] == 0 || l.Widths[3] == 0 {
		t.Fatalf("width 30: %v", l.Widths)
	}
}

func TestComputeRespectsMax(t *testing.T) {
	cols := []Column{
		{Title: "A", Min: 5, Max: 8, Flex: 1, Priority: 2},
		{Title: "B", Min: 5, Max: 10, Flex: 1, Priority: 1},
	}
	l := Compute(cols, 100, 1)
	if l.Widths[0] != 8 || l.Widths[1] != 10 {
		t.Fatalf("widths = %v", l.Widths)
	}
}

func TestRowTruncatesANSI(t *testing.T) {
	cols := []Column{{Title: "A", Min: 6, Priority: 1}, {Title: "B", Min: 5, Priority: 2, Align: Right}}
	l := Compute(cols, 12, 1)
	styled := lipgloss.NewStyle().Foreground(lipgloss.Color("#ff0000")).Render("abcdefghijklmnop")
	row := l.Row([]string{styled, "7"}, 1)
	if w := ansi.StringWidth(row); w != 12 {
		t.Fatalf("visible width = %d: %q", w, row)
	}
	plain := ansi.Strip(row)
	if !strings.HasPrefix(plain, "abcde… ") || !strings.HasSuffix(plain, "    7") {
		t.Fatalf("row = %q", plain)
	}
}

func TestHeader(t *testing.T) {
	cols := []Column{{Title: "A", Min: 4, Priority: 1}, {Title: "BB", Min: 4, Priority: 2, Align: Right}}
	l := Compute(cols, 9, 1)
	if got := ansi.Strip(l.Header(cols, lipgloss.NewStyle())); got != "A      BB" {
		t.Fatalf("header = %q", got)
	}
}

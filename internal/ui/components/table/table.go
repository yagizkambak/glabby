// Package table lays out responsive tables: columns are hidden by priority
// when the width is short and flex columns absorb leftover width.
package table

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// Align is the horizontal alignment of a column.
type Align int

// Alignments.
const (
	Left Align = iota
	Right
)

// Column describes one table column.
type Column struct {
	Title    string
	Min      int // minimum cell width (content is truncated with "…" below this)
	Max      int // 0 = unbounded
	Flex     int // share of leftover width; 0 = fixed at Min
	Priority int // higher = kept longer; lowest priorities are hidden first
	Align    Align
}

// Layout is the computed column widths; 0 means hidden.
type Layout struct {
	Widths []int
	aligns []Align
}

// Compute sizes the columns for width with gap cells between visible columns.
func Compute(cols []Column, width, gap int) Layout {
	w := make([]int, len(cols))
	for i, c := range cols {
		w[i] = c.Min
	}
	for visibleWidth(w, gap) > width {
		if !hideLowest(cols, w) {
			break
		}
	}
	distribute(cols, w, width-visibleWidth(w, gap))
	al := make([]Align, len(cols))
	for i, c := range cols {
		al[i] = c.Align
	}
	return Layout{Widths: w, aligns: al}
}

// visibleWidth is the total width of the visible (non-zero) columns plus gaps.
func visibleWidth(w []int, gap int) int {
	sum, n := 0, 0
	for _, x := range w {
		if x > 0 {
			sum += x
			n++
		}
	}
	if n > 1 {
		sum += gap * (n - 1)
	}
	return sum
}

// hideLowest hides the visible column with the lowest priority; false when
// none is left.
func hideLowest(cols []Column, w []int) bool {
	lowest := -1
	for i := range cols {
		if w[i] > 0 && (lowest < 0 || cols[i].Priority < cols[lowest].Priority) {
			lowest = i
		}
	}
	if lowest < 0 {
		return false
	}
	w[lowest] = 0
	return true
}

// growable reports whether column i is visible, flexible and below its Max.
func growable(cols []Column, w []int, i int) bool {
	c := cols[i]
	return w[i] > 0 && c.Flex > 0 && (c.Max == 0 || w[i] < c.Max)
}

// room is how much column i may still grow.
func room(c Column, w, want int) int {
	if c.Max > 0 {
		return min(want, c.Max-w)
	}
	return want
}

func distribute(cols []Column, w []int, left int) {
	for left > 0 {
		sumFlex := 0
		for i, c := range cols {
			if growable(cols, w, i) {
				sumFlex += c.Flex
			}
		}
		if sumFlex == 0 {
			return
		}
		given := shareFlex(cols, w, left, sumFlex)
		if given == 0 {
			// Remainder goes to the highest-priority flex column that can grow.
			given = giveRemainder(cols, w, left)
			if given < 0 {
				return
			}
		}
		left -= given
	}
}

// shareFlex hands left out to growable columns by Flex weight and returns the
// amount given.
func shareFlex(cols []Column, w []int, left, sumFlex int) int {
	given := 0
	for i, c := range cols {
		if growable(cols, w, i) {
			add := room(c, w[i], left*c.Flex/sumFlex)
			w[i] += add
			given += add
		}
	}
	return given
}

// giveRemainder gives left to the best growable column; -1 when none can grow.
func giveRemainder(cols []Column, w []int, left int) int {
	best := bestGrowable(cols, w)
	if best < 0 {
		return -1
	}
	add := room(cols[best], w[best], left)
	w[best] += add
	return add
}

func bestGrowable(cols []Column, w []int) int {
	best := -1
	for i, c := range cols {
		if growable(cols, w, i) && (best < 0 || c.Priority > cols[best].Priority) {
			best = i
		}
	}
	return best
}

func fitCell(s string, w int, a Align, fill lipgloss.Style) string {
	s = ansi.Truncate(s, w, "…")
	pad := strings.Repeat(" ", max(w-ansi.StringWidth(s), 0))
	if a == Right {
		return fill.Render(pad) + s
	}
	return s + fill.Render(pad)
}

// Header renders the column titles in style, aligned like the rows.
func (l Layout) Header(cols []Column, style lipgloss.Style) string {
	cells := make([]string, len(cols))
	for i, c := range cols {
		cells[i] = style.Render(c.Title)
	}
	return l.join(cells, 1, style)
}

// Row renders pre-styled cells; truncation is ANSI-aware.
func (l Layout) Row(cells []string, gap int) string {
	return l.RowStyled(cells, gap, lipgloss.NewStyle())
}

// RowStyled is Row with fill applied to the padding and gaps (selection background).
func (l Layout) RowStyled(cells []string, gap int, fill lipgloss.Style) string {
	return l.join(cells, gap, fill)
}

func (l Layout) join(cells []string, gap int, fill lipgloss.Style) string {
	var parts []string
	for i, w := range l.Widths {
		if w == 0 || i >= len(cells) {
			continue
		}
		parts = append(parts, fitCell(cells[i], w, l.align(i), fill))
	}
	return strings.Join(parts, fill.Render(strings.Repeat(" ", gap)))
}

func (l Layout) align(i int) Align {
	if i < len(l.aligns) {
		return l.aligns[i]
	}
	return Left
}

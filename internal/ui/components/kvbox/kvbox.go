// Package kvbox draws the bordered detail box under a list: a title in the top
// border and key/value rows inside. A leaf package, like the other components.
package kvbox

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/ui/textfmt"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

const (
	// KeyWidth is the width of the key column of a Row.
	KeyWidth = 12
	// MinWidth is the narrowest box that still shows a border, a title cell and one body cell.
	MinWidth = 8
	// frameCols is what the side borders and their padding take from width.
	frameCols = 4
	// titleCols is what "┌─ ", " " and "┐" take around the title.
	titleCols = 5
)

// Row is one "key   value" line: the key dim and padded to KeyWidth, the value
// already styled by the caller.
func Row(key, val string) string {
	return theme.Dim.Render(textfmt.Fit(key, KeyWidth)) + val
}

// Box draws body in a box of exactly width columns and height lines (at least
// two): longer lines are cut, missing ones left blank. title may be styled.
// Narrower than MinWidth nothing is drawn.
func Box(title string, body []string, width, height int) []string {
	return BoxStyled(title, body, width, height, theme.Border)
}

// BoxStyled is Box with the border drawn in border (a focused box).
func BoxStyled(title string, body []string, width, height int, border lipgloss.Style) []string {
	if width < MinWidth || height < 2 {
		return nil
	}
	t := ansi.Truncate(title, width-titleCols-1, "…")
	top := border.Render("┌─ ") + t + border.Render(" "+strings.Repeat("─", width-titleCols-ansi.StringWidth(t))+"┐")
	out := []string{top}
	for i := range height - 2 {
		line := ""
		if i < len(body) {
			line = body[i]
		}
		out = append(out, border.Render("│ ")+textfmt.Fit(line, width-frameCols)+border.Render(" │"))
	}
	return append(out, border.Render("└"+strings.Repeat("─", width-2)+"┘"))
}

// Actions is the key row of a box: each key bright, its label dim, three
// spaces between pairs.
func Actions(pairs ...[2]string) string {
	parts := make([]string, len(pairs))
	for i, p := range pairs {
		parts[i] = theme.Key.Render(p[0]) + theme.Dim.Render(" "+p[1])
	}
	return strings.Join(parts, "   ")
}

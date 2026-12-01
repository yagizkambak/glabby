package pipeline

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/ui/textfmt"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

func renderBoxTop(title string, width int, bs lipgloss.Style) string {
	if width <= 2 {
		return bs.Render(strings.Repeat("─", max(width, 0)))
	}
	lead := "┌─ "
	if title == "" {
		return bs.Render("┌" + strings.Repeat("─", width-2) + "┐")
	}
	maxTitle := max(width-ansi.StringWidth(lead)-2, 0)
	t := ansi.Truncate(title, maxTitle, "…")
	used := ansi.StringWidth(lead) + ansi.StringWidth(t) + 1 // +1 for trailing space
	fill := max(width-used-1, 0)                             // -1 for "┐"
	return bs.Render(lead) + t + bs.Render(" "+strings.Repeat("─", fill)+"┐")
}

func boxInnerWidth(width int) int {
	if width >= 5 {
		return width - 4
	}
	return max(width-2, 0)
}

func boxRow(content string, width int) string {
	if width <= 2 {
		return strings.Repeat(" ", max(width, 0))
	}
	if width < 5 {
		return theme.Border.Render("│") + textfmt.FitEllipsis(content, width-2) + theme.Border.Render("│")
	}
	return theme.Border.Render("│ ") + textfmt.FitEllipsis(content, width-4) + theme.Border.Render(" │")
}

func boxBottom(width int) string {
	if width <= 2 {
		return theme.Border.Render(strings.Repeat("─", max(width, 0)))
	}
	return theme.Border.Render("└" + strings.Repeat("─", width-2) + "┘")
}

func renderBoxTopWithRight(title, right string, width int, bs lipgloss.Style) string {
	if right == "" {
		return renderBoxTop(title, width, bs)
	}
	rw := ansi.StringWidth(right)
	tw := ansi.StringWidth(title)
	if width < 9+tw+rw {
		return renderBoxTop(title, width, bs)
	}
	fill := width - 8 - tw - rw
	return bs.Render("┌─ ") + title + bs.Render(" "+strings.Repeat("─", fill)+" ") + right + bs.Render(" ─┐")
}

// blankLines is height rows of width spaces: a panel too small to draw a frame.
func blankLines(width, height int) []string {
	out := make([]string, height)
	for i := range out {
		out[i] = strings.Repeat(" ", width)
	}
	return out
}

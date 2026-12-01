// Package stages renders the one-glyph-per-stage pipeline strip.
package stages

import (
	"strings"

	"github.com/charmbracelet/lipgloss"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

// Render draws one glyph per stage joined by dashes. With w > 0 the strip is
// clamped (trailing stages become "…") and padded to exactly w cells; with
// w <= 0 it is returned unclamped and unpadded. bg decorates every segment,
// for example with the selected-row background.
func Render(ss []model.StageSummary, w, frame int, bg func(lipgloss.Style) lipgloss.Style) string {
	keep, trunc := len(ss), false
	if w > 0 && 2*keep-1 > w {
		keep, trunc = max(w/2, 0), true
	}
	var b strings.Builder
	used := 0
	for i := range keep {
		if i > 0 {
			b.WriteString(bg(theme.Dim).Render("─"))
			used++
		}
		b.WriteString(bg(theme.StatusStyle(ss[i].Status)).Render(glyph(ss[i].Status, frame)))
		used++
	}
	if trunc {
		b.WriteString(bg(theme.Dim).Render("…"))
		used++
	}
	if w > 0 {
		b.WriteString(bg(lipgloss.NewStyle()).Render(strings.Repeat(" ", max(w-used, 0))))
	}
	return b.String()
}

func glyph(s model.Status, frame int) string {
	if s == model.StatusSuccess || s == model.StatusFailed {
		return "●"
	}
	return theme.StatusIcon(s, frame)
}

package environments

import (
	"github.com/charmbracelet/lipgloss"

	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

// glint is the production celebration: a band of Pending-coloured cells that
// runs over one environment's name from tick frame start until end.
type glint struct {
	name       string
	start, end int
}

// nameCell renders an environment name, with the glint over it while running.
func (v *View) nameCell(name string, style func(lipgloss.Style) lipgloss.Style, bold bool) string {
	base := style(lipgloss.NewStyle().Bold(bold))
	g := v.glint
	if g.name != name || v.frame >= g.end {
		return base.Render(name)
	}
	r := []rune(name)
	lo, hi := ui.GlintSpan(len(r), v.frame-g.start)
	if lo >= hi {
		return base.Render(name)
	}
	lit := style(theme.Warn.Bold(bold))
	return base.Render(string(r[:lo])) + lit.Render(string(r[lo:hi])) + base.Render(string(r[hi:]))
}

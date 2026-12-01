package ui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/app"
	"gitlab.com/yagizkambak/glabby/internal/download"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

const (
	dlBarCells   = 8
	dlFullWidth  = 100 // below this only the percentage is shown
	dlMinLeft    = 24  // the badges and the start of the project must survive
	kib, mib     = 1 << 10, 1 << 20
	dlGapToRight = "   "
)

// withDownload puts the download part before right when it fits and leaves
// leftW cells (at most dlMinLeft) for the left side; otherwise right as is.
func (s *Shell) withDownload(right string, leftW int) string {
	if s.deps.Downloads == nil {
		return right
	}
	p, ok := s.deps.Downloads.Progress()
	if !ok {
		return right
	}
	part := downloadPart(p, s.width)
	if s.width-ansi.StringWidth(part)-ansi.StringWidth(right)-1 < min(leftW, dlMinLeft) {
		return right
	}
	return part + right
}

// downloadPart renders the running download followed by three spaces.
func downloadPart(p download.Progress, width int) string {
	arrow := theme.Info.Bold(true).Render("↓ ")
	if p.Total <= 0 {
		return arrow + sizeText(p.Done, p.Done, false) + dlGapToRight
	}
	pct := min(99, int(float64(min(p.Done, p.Total))/float64(p.Total)*100))
	if width < dlFullWidth {
		return arrow + lipgloss.NewStyle().Bold(true).Render(fmt.Sprintf("%d%%", pct)) + dlGapToRight
	}
	filled := pct * dlBarCells / 100
	bar := theme.Info.Render(strings.Repeat("▰", filled) + strings.Repeat("▱", dlBarCells-filled))
	return arrow + bar + lipgloss.NewStyle().Bold(true).Render(fmt.Sprintf(" %d%%", pct)) +
		theme.Dim.Render(" "+sizeText(p.Done, p.Total, true)) + dlGapToRight
}

// sizeText formats done (and total) in one unit: MiB from 1 MiB up, else KiB.
func sizeText(done, total int64, both bool) string {
	unit, div := "KiB", float64(kib)
	if total >= mib {
		unit, div = "MiB", float64(mib)
	}
	if !both {
		return fmt.Sprintf("%.1f %s", float64(done)/div, unit)
	}
	return fmt.Sprintf("%.1f/%.1f %s", float64(done)/div, float64(total)/div, unit)
}

// fitLeft shortens the left side of the top bar to room cells while a download
// runs, so that the start of the project name survives: the host goes first,
// then the context badge shrinks (to 3 cells at least). full is the unshortened side.
func (s *Shell) fitLeft(full, roPart string, room int) string {
	if ansi.StringWidth(full) <= room {
		return full
	}
	name := s.ctxName()
	left := func(name string) string {
		return theme.Badge.Render(" "+app.Name+" ") + " " + theme.CtxBadge.Render(" "+name+" ") + roPart + "  " + renderProject("", s.deps.Project)
	}
	out := left(name)
	if over := ansi.StringWidth(out) - room; over > 0 {
		if keep := max(ansi.StringWidth(name)-over, 3); keep < ansi.StringWidth(name) {
			out = left(ansi.Truncate(name, keep, "…"))
		}
	}
	return out
}

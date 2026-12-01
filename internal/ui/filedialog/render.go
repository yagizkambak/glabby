package filedialog

import (
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/listview"
	"gitlab.com/yagizkambak/glabby/internal/ui/textfmt"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

const (
	maxListW   = 68
	maxCancelW = 52
	maxRows    = 6  // the box is maxRows+9 lines: it fits the 15 body rows of an 80x20 terminal
	hideTypeW  = 63 // below this terminal width the TYPE column goes
	typeW      = 10
	sizeW      = 10
	noteW      = 12
	markerW    = listview.MarkerWidth
	maxErrRows = 3
)

// View renders the dialog within w columns; "" when idle.
func (d *Dialog) View(w int) string {
	d.syncCancel()
	switch d.mode {
	case canceling:
		return d.cancelView(w)
	case idle:
		return ""
	}
	boxW := min(w, maxListW)
	if boxW < 4 {
		return ansi.Truncate(textsafe.Text(d.src.Title), max(boxW, 0), "")
	}
	cw := contentW(boxW)
	rows := []string{d.title(cw), ""}
	switch {
	case d.mode == loading:
		rows = append(rows, theme.Dim.Render(d.loadingText()))
	case d.err != nil:
		rows = append(rows, d.errRows(cw)...)
	default:
		rows = append(rows, d.listRows(w, cw)...)
		rows = append(rows, "", d.pathRow(cw))
	}
	rows = append(rows, "", d.actions())
	return box(rows, boxW)
}

func contentW(boxW int) int { return boxW - 2 - 2*padX(boxW) }

func padX(boxW int) int {
	if boxW-2 < 4 {
		return 0
	}
	return 1
}

// box draws rows inside a rounded Border frame of total width boxW.
func box(rows []string, boxW int) string {
	px := padX(boxW)
	cw := contentW(boxW)
	margin := strings.Repeat(" ", px)
	b := theme.Border
	lines := make([]string, 0, len(rows)+2)
	lines = append(lines, b.Render("╭"+strings.Repeat("─", boxW-2)+"╮"))
	for _, r := range rows {
		fit := ansi.Truncate(r, cw, "…")
		pad := strings.Repeat(" ", max(cw-ansi.StringWidth(fit), 0))
		lines = append(lines, b.Render("│")+margin+fit+pad+margin+b.Render("│"))
	}
	lines = append(lines, b.Render("╰"+strings.Repeat("─", boxW-2)+"╯"))
	return strings.Join(lines, "\n")
}

func (d *Dialog) loadingText() string {
	if d.src.Loading == "" {
		return "loading files…"
	}
	return textsafe.Text(d.src.Loading)
}

func (d *Dialog) title(cw int) string {
	left := lipgloss.NewStyle().Bold(true).Render(textsafe.Text(d.src.Title))
	s := d.src
	tail := textsafe.Text(s.Subject)
	if s.Status != "" {
		tail += " " + theme.StatusStyle(s.Status).Render(theme.StatusIcon(s.Status, 0)+" "+statusLabel(s.Status))
	}
	right := tail
	if room := cw - ansi.StringWidth(left) - 1 - ansi.StringWidth(tail) - 1; s.Lead != "" && room >= 1 {
		right = ansi.Truncate(textsafe.Text(s.Lead), room, "…") + " " + tail
	} else if r := cw - ansi.StringWidth(tail) - 1; r < ansi.StringWidth(left) {
		left = ansi.Truncate(left, max(r, 0), "…") // the id and the status matter more
	}
	return textfmt.JoinLR(left, right, cw)
}

func statusLabel(s model.Status) string {
	switch s {
	case model.StatusSuccess:
		return "passed"
	case model.StatusPending, model.StatusWaitingForResource, model.StatusPreparing, model.StatusScheduled:
		return "pending"
	}
	return textsafe.Text(string(s))
}

func (d *Dialog) errRows(cw int) []string {
	lines := strings.Split(ansi.Wrap("⚠ "+ui.ErrText(d.err), cw, ""), "\n")
	if len(lines) > maxErrRows {
		lines = append(lines[:maxErrRows-1], ansi.Truncate(lines[maxErrRows-1]+"…", cw, "…"))
	}
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = theme.Warn.Render(l)
	}
	return out
}

func (d *Dialog) pathRow(cw int) string {
	if d.warn != "" {
		return theme.Warn.Render(ansi.Truncate(textsafe.Text("⚠ "+d.warn), cw, "…"))
	}
	room := max(cw-2, 0)
	p := textsafe.Text(d.path)
	if ansi.StringWidth(p) > room && room > 0 {
		p = ansi.TruncateLeft(p, ansi.StringWidth(p)-room+1, "…")
	}
	return theme.Info.Render("→") + " " + p
}

func (d *Dialog) actions() string {
	enter := theme.OK.Render("Download")
	key := theme.Key.Render("[enter]")
	if d.mode != listing || d.noEnter() {
		enter, key = theme.Dim.Render("Download"), theme.Dim.Render("[enter]")
	}
	if d.mode != listing || d.err != nil {
		return theme.Key.Render("[esc]") + " Close"
	}
	return key + " " + enter + "   " + theme.Key.Render("[j/k]") + " Select   " + theme.Key.Render("[esc]") + " Close"
}

// cancelView asks whether to stop the running download.
func (d *Dialog) cancelView(w int) string {
	p, _ := d.deps.Downloads.Progress() // View ran syncCancel: the download is still running
	boxW := min(w, maxCancelW)
	if boxW < 4 {
		return ansi.Truncate("Cancel download?", max(boxW, 0), "")
	}
	state := textfmt.Bytes(p.Done)
	if p.Total > 0 {
		state = strconv.FormatInt(p.Done*100/p.Total, 10) + "% of " + textfmt.Bytes(p.Total)
	}
	rest := " · " + state
	name := ansi.Truncate(textsafe.Text(p.Name), max(contentW(boxW)-ansi.StringWidth(rest), 0), "…")
	rows := []string{
		lipgloss.NewStyle().Bold(true).Render("Cancel download?"), "",
		name + rest,
		"The partial file is removed.", "",
		theme.Key.Render("[y/enter]") + " " + lipgloss.NewStyle().Foreground(theme.ColorFail).Render("Cancel download") + "   " + theme.Key.Render("[n/esc]") + " Keep",
	}
	return box(rows, boxW)
}

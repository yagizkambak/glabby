package filedialog

import (
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"

	"gitlab.com/yagizkambak/glabby/internal/textsafe"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/listview"
	"gitlab.com/yagizkambak/glabby/internal/ui/textfmt"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

// cell is one column of a row: text fitted to w and drawn in style.
type cell struct {
	text  string
	w     int
	right bool
	style lipgloss.Style
	gap   int // spaces after the cell
}

// columns returns the column widths for a terminal width w.
func columns(cw int, showType bool) (nameW int) {
	nameW = cw - markerW - 1 - sizeW - 2 - noteW
	if showType {
		nameW -= typeW + 1
	}
	return max(nameW, 1)
}

// line joins cells; bg decorates every piece (the Selected background).
func line(marker string, cells []cell, bg func(lipgloss.Style) lipgloss.Style) string {
	var b strings.Builder
	b.WriteString(marker)
	for _, c := range cells {
		fit := textfmt.FitEllipsis(c.text, c.w)
		if c.right {
			fit = textfmt.FitRightEllipsis(c.text, c.w)
		}
		b.WriteString(bg(c.style).Render(fit))
		b.WriteString(bg(lipgloss.NewStyle()).Render(strings.Repeat(" ", c.gap)))
	}
	return b.String()
}

func plain(s lipgloss.Style) lipgloss.Style { return s }

// listRows renders the header and at most maxRows file rows.
func (d *Dialog) listRows(w, cw int) []string {
	showType := d.src.ShowType && w >= hideTypeW
	nameW := columns(cw, showType)
	off, end := d.cur.Window(maxRows, len(d.items))
	head := "FILE"
	if end-off < len(d.items) { // the list is cut: say how much is shown
		head += " · " + strconv.Itoa(end-off) + " of " + strconv.Itoa(len(d.items))
	}
	rows := []string{line(strings.Repeat(" ", markerW), d.cells(head, "TYPE", "SIZE", textsafe.Text(d.src.NoteHead), nameW, showType, theme.Dim), plain)}
	for i := off; i < end; i++ {
		rows = append(rows, d.row(d.items[i], i == d.cur.Sel, nameW, showType))
	}
	return rows
}

func (d *Dialog) cells(name, typ, sz, note string, nameW int, showType bool, st lipgloss.Style) []cell {
	cs := []cell{{text: name, w: nameW, style: st, gap: 1}}
	if showType {
		cs = append(cs, cell{text: typ, w: typeW, style: st, gap: 1})
	}
	return append(cs, cell{text: sz, w: sizeW, right: true, style: st, gap: 2}, cell{text: note, w: noteW, style: st})
}

func (d *Dialog) row(it Item, sel bool, nameW int, showType bool) string {
	bg, _ := listview.RowStyle(sel)
	marker := bg(lipgloss.NewStyle()).Render(" ") + bg(lipgloss.NewStyle()).Render(" ")
	if sel {
		marker = bg(theme.Accent).Render("▌") + bg(lipgloss.NewStyle()).Render(" ")
	}
	note, warn, why := it.status(d.clock())
	noteSt := theme.Dim
	switch {
	case d.deps.Downloads != nil && d.deps.Downloads.Saved(it.Req):
		note, noteSt = "✓ saved", theme.OK
	case warn:
		noteSt = theme.Warn
	}
	name, typ, sz := lipgloss.NewStyle(), theme.Accent2, lipgloss.NewStyle()
	if why != "" {
		name, typ, sz = theme.Dim, theme.Dim, theme.Dim
	}
	f := it.Req.File
	cs := d.cells(textsafe.Text(f.Display), textsafe.Text(it.Type), textfmt.Bytes(f.Size), textsafe.Text(note), nameW, showType, name)
	for i := range cs {
		switch {
		case i == len(cs)-1:
			cs[i].style = noteSt
		case showType && i == 1:
			cs[i].style = typ
		case i == len(cs)-2:
			cs[i].style = sz
		}
	}
	return line(marker, cs, bg)
}

// span is a remaining time as "3 days", "5 hours" or "12 minutes".
func span(r time.Duration) string {
	switch {
	case r >= 24*time.Hour:
		return plural(int(r/(24*time.Hour)), "day")
	case r >= time.Hour:
		return plural(int(r/time.Hour), "hour")
	}
	return strconv.Itoa(max(int(r/time.Minute), 1)) + " min"
}

func plural(n int, unit string) string {
	if n == 1 {
		return "1 " + unit
	}
	return strconv.Itoa(n) + " " + unit + "s"
}

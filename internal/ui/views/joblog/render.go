package joblog

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/textsafe"
	"gitlab.com/yagizkambak/glabby/internal/trace"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/textfmt"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

// View renders the header, the visible window of the log and the search line.
// It does not change the view: Update keeps the cursor and window in range.
func (v *View) View(width, height int) string {
	if width <= 0 || height <= 0 {
		return ""
	}
	out := v.header(width)
	body := v.bodyHeight(height)
	top := windowTop(v.cursor, v.top, v.rows(), body)
	out = append(out, v.bodyLines(width, top, body)...)
	if v.searching || v.query != "" {
		for len(out) < height-1 {
			out = append(out, "")
		}
		out = append(out, v.searchLine(width))
	}
	if len(out) > height {
		out = out[:height]
	}
	res := strings.Join(out, "\n")
	switch {
	case v.dl.Active():
		return ui.Overlay(res, v.dl.View(width), width, height)
	case v.pending.Active():
		return ui.Overlay(res, v.pending.View(width), width, height)
	}
	return res
}

// bodyLines renders the body rows from display row top, or the empty message.
func (v *View) bodyLines(width, top, body int) []string {
	rows := v.rows()
	if rows == 0 {
		if body <= 0 {
			return nil
		}
		msg := "waiting for output…"
		if v.haveState && v.state.Status.Terminal() {
			msg = "no output"
		}
		return []string{theme.Dim.Render(msg)}
	}
	lines := v.doc.Lines()
	gw := len(strconv.Itoa(max(v.idx.n+1, 1)))
	var out []string
	for r := top; r < top+body && r < rows; r++ {
		li := v.lineAt(r)
		out = append(out, v.row(lines[li], li, r == v.cursor, v.inSelection(li), width, gw))
	}
	return out
}

func (v *View) searchLine(width int) string {
	s := theme.Accent.Render("/") + textsafe.Text(v.input)
	if v.searching {
		s += theme.Accent.Render("▏")
	} else {
		s = theme.Accent.Render("/") + textsafe.Text(v.query)
		if v.notice != "" {
			s += "  " + theme.Warn.Render(v.notice)
		}
	}
	return ansi.Truncate(s, width, "…")
}

// row renders one visible line; only called for the visible window.
func (v *View) row(l trace.Line, li int, selected, picked bool, width, gw int) string {
	return ansi.Truncate(v.rowFull(l, li, selected, picked, width, gw), width, "")
}

// rowFull composes the row; row clamps it so tiny widths never overflow.
func (v *View) rowFull(l trace.Line, li int, selected, picked bool, width, gw int) string {
	mark, num := " ", theme.Dim.Render(fmt.Sprintf("%*d ", gw, li+1))
	if selected {
		mark = theme.Accent.Render("▌")
		num = theme.Accent.Render(fmt.Sprintf("%*d ", gw, li+1))
	}
	if picked {
		if !selected {
			mark = theme.Accent.Render("┃")
		}
		num = theme.Accent.Render(fmt.Sprintf("%*d ", gw, li+1))
	}
	avail := max(width-1-gw-1, 0)
	indent := strings.Repeat("  ", min(l.Depth, 8))
	if l.Header {
		m := "▾"
		if v.folded[li] {
			m = "▸"
		}
		dur := ""
		if l.Duration > 0 {
			dur = textfmt.Short(l.Duration)
		}
		head := ansi.Truncate(indent+m+" "+ansi.Strip(textfmt.SanitizeRow(l.Text, avail)), max(avail-len(dur)-1, 0), "…")
		pad := max(avail-ansi.StringWidth(head)-len(dur), 0)
		// The rule fills the gap; a space on each side keeps the text readable.
		rule := strings.Repeat(" ", pad)
		if dur != "" && pad >= 3 {
			rule = " " + strings.Repeat("─", pad-2) + " "
		} else if dur == "" && pad >= 2 {
			rule = " " + strings.Repeat("─", pad-1)
		}
		return mark + num + theme.Info.Render(head) + theme.Border.Render(rule) + theme.Dim.Render(dur)
	}
	return mark + num + ansi.Truncate(indent+textfmt.SanitizeRow(l.Text, avail), avail, "…") + "\x1b[0m"
}

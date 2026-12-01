// Package listview holds the small pieces every list view repeats: the search
// box, the selection cursor, the body with its empty states, and the table
// header and row styling. Views combine them by composition. The package is a
// leaf: it does not import internal/ui.
package listview

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/textsafe"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/table"
	"gitlab.com/yagizkambak/glabby/internal/ui/textfmt"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

// MarkerWidth is the width of the selection marker column ("▌ ").
const MarkerWidth = 2

const (
	// sgrRowBudgetFactor scales width for textsafe.Row's byte cap: a TrueColor
	// selected table row carries fg+bg SGR per cell and stage glyph, which exceeds
	// textsafe.Row's 4*width+256 budget at 80 columns. textfmt.Fit still enforces
	// the exact display width afterwards.
	sgrRowBudgetFactor = 12
	// maxScanWidth bounds width before multiplying by sgrRowBudgetFactor so
	// extreme widths cannot overflow int in textsafe.Row.
	maxScanWidth = 1024
)

// Outcome is what a key press did to a Search.
type Outcome int

// Search outcomes.
const (
	None    Outcome = iota
	Edited          // the query changed
	Applied         // enter: the box closed, the query stays
	Cleared         // esc: the box closed and the query was dropped
	Up              // the cursor should move up
	Down            // the cursor should move down
)

// Search is the "/" search box state.
type Search struct {
	active bool
	query  string
}

// Start opens the search box.
func (s *Search) Start() { s.active = true }

// Active reports whether the box has keyboard focus.
func (s *Search) Active() bool { return s.active }

// Query is the current query text.
func (s *Search) Query() string { return s.query }

// Set replaces the query without opening the box.
func (s *Search) Set(q string) { s.query = q }

// Clear drops the query and closes the box.
func (s *Search) Clear() { s.active, s.query = false, "" }

// Key edits the query for one key press and says what happened.
func (s *Search) Key(m tea.KeyMsg) Outcome {
	switch m.Type {
	case tea.KeyEsc:
		s.Clear()
		return Cleared
	case tea.KeyEnter:
		s.active = false
		return Applied
	case tea.KeyBackspace:
		if r := []rune(s.query); len(r) > 0 {
			s.query = string(r[:len(r)-1])
		}
		return Edited
	case tea.KeySpace:
		s.query += " "
		return Edited
	case tea.KeyRunes:
		s.query += textsafe.Typed(m.Runes)
		return Edited
	case tea.KeyDown:
		return Down
	case tea.KeyUp:
		return Up
	}
	return None
}

// Line renders the search prompt padded to width.
func (s *Search) Line(width int) string {
	return textfmt.Fit(theme.Accent.Render("/ ")+textsafe.Text(s.query)+theme.Accent.Render("█"), width)
}

// Cursor is the selected row index.
type Cursor struct {
	Sel int
}

// Move applies a navigation key over n rows and reports whether the key was
// one. page is the pgup/pgdown step; 0 ignores those keys. An out-of-range Sel
// is pulled back into [0, n-1] by j/down.
func (c *Cursor) Move(key string, n, page int) bool {
	switch key {
	case "j", "down":
		c.Sel = min(c.Sel+1, max(n-1, 0))
	case "k", "up":
		c.Sel = max(c.Sel-1, 0)
	case "g", "home":
		c.Sel = 0
	case "G", "end":
		c.Sel = max(n-1, 0)
	case "pgdown":
		if page <= 0 {
			return false
		}
		c.Sel = min(c.Sel+page, max(n-1, 0))
	case "pgup":
		if page <= 0 {
			return false
		}
		c.Sel = max(c.Sel-page, 0)
	default:
		return false
	}
	return true
}

// Clamp keeps the selection inside [0, n-1] (0 when n is 0).
func (c *Cursor) Clamp(n int) {
	c.Sel = max(min(c.Sel, n-1), 0)
}

// Window returns the half-open row range [off, end) to draw in rows lines: the
// selection sits on the last line once it passes the first screenful.
func (c *Cursor) Window(rows, n int) (off, end int) {
	off = max(c.Sel-rows+1, 0)
	return off, max(min(n, off+rows), off)
}

// Spec describes a list body.
type Spec struct {
	Loaded  bool
	Err     error
	ErrText func(error) string // renders Err; nil uses Error()
	What    string             // "pipelines": "could not load <What>: ..."
	Empty   string             // shown when N == 0
	NoMatch string             // shown when the filter hides every row; used when Total > 0 and N == 0
	Total   int                // rows before filtering; views must set it: 0 means N is the total, so NoMatch would never show
	Rows    int                // body height
	Sel     int
	N       int
	Row     func(i int, sel bool) string
}

// Body returns at least Spec.Rows lines, each at most width cells wide: the
// rows (or one status line) padded with empty lines.
func Body(s Spec, width int) []string {
	var body []string
	switch {
	case !s.Loaded && s.Err != nil:
		body = []string{theme.Warn.Render(ansi.Truncate(textsafe.Text("could not load "+s.What+": "+errString(s)), width, "…"))}
	case !s.Loaded:
		body = []string{theme.Dim.Render(ansi.Truncate("loading…", width, "…"))}
	case s.N == 0 && s.Total == 0:
		body = []string{theme.Dim.Render(ansi.Truncate(textsafe.Text(s.Empty), width, "…"))}
	case s.N == 0:
		body = []string{theme.Dim.Render(ansi.Truncate(textsafe.Text(s.NoMatch), width, "…"))}
	default:
		c := Cursor{Sel: s.Sel}
		off, end := c.Window(s.Rows, s.N)
		scanW := min(max(width, 0), maxScanWidth) * sgrRowBudgetFactor
		for i := off; i < end; i++ {
			body = append(body, fitRow(s.Row(i, i == s.Sel), scanW, width))
		}
	}
	for len(body) < s.Rows {
		body = append(body, "")
	}
	return body
}

// fitRow sanitises and fits one table row, terminating any SGR sequence so
// styling cannot bleed into following rows while leaving plain rows untouched.
func fitRow(raw string, scanW, width int) string {
	line := textfmt.Fit(textsafe.Row(raw, scanW), width)
	if strings.Contains(line, "\x1b[") && !strings.HasSuffix(line, ansi.ResetStyle) {
		line += ansi.ResetStyle
	}
	return line
}

func errString(s Spec) string {
	if s.ErrText != nil {
		return s.ErrText(s.Err)
	}
	return s.Err.Error()
}

// Header renders the column titles after a blank marker column, cut to width.
func Header(layout table.Layout, cols []table.Column, width int) string {
	if width <= 0 {
		return ""
	}
	pad := min(MarkerWidth, width)
	return theme.Dim.Render(strings.Repeat(" ", pad)) +
		ansi.Truncate(layout.Header(cols, theme.Dim), width-pad, "")
}

// RowStyle returns the background decorator and marker for a row.
func RowStyle(selected bool) (bg func(lipgloss.Style) lipgloss.Style, marker string) {
	bg = func(s lipgloss.Style) lipgloss.Style {
		if selected {
			return s.Background(theme.ColorSelected)
		}
		return s
	}
	marker = strings.Repeat(" ", MarkerWidth)
	if selected {
		marker = "▌ "
	}
	return bg, marker
}

// Marker is the marker column of a table row: the accent bar on the selected
// background for the selected row, blank otherwise.
func Marker(selected bool) string {
	_, m := RowStyle(selected)
	if !selected {
		return m
	}
	return theme.Accent.Background(theme.ColorSelected).Render(m)
}

package listview

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/kvbox"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/table"
	"gitlab.com/yagizkambak/glabby/internal/ui/textfmt"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

// Screen is the layout of a list screen: the filter line, the table, the
// count line and the detail box of the selected row.
type Screen struct {
	Filter string // the first line, already rendered
	State  string // shown instead of the table when N is 0, already rendered
	Cols   []table.Column
	Gap    int
	N      int // rows loaded
	Total  int // rows on the server, for the count line
	// NoTotal is for a list the server does not count: the count line reads
	// " 8 tags", or " 8+ tags" while More pages remain; Total is ignored.
	NoTotal bool
	More    bool
	Sel     int
	Noun    string // "packages": " 8 of 214 packages"
	Row     func(i int, selected bool, l table.Layout) string
	// BoxLines is the height of the detail box; Box draws it for the width
	// (nil for none). The box is dropped when it would leave no row.
	BoxLines int
	Box      func(width int) []string
}

// Render draws the screen in w columns and h lines.
func (s Screen) Render(w, h int) string {
	if w <= 0 || h <= 0 {
		return ""
	}
	lines := []string{s.Filter}
	if s.N == 0 {
		return join(append(lines, s.State), h)
	}
	chrome := 3 + s.BoxLines
	showBox := s.Box != nil && h >= chrome+1 && w >= kvbox.MinWidth
	rows := max(h-3, 0)
	if showBox {
		rows = h - chrome
	}
	layout := table.Compute(s.Cols, max(w-MarkerWidth, 0), s.Gap)
	lines = append(lines, Header(layout, s.Cols, w))
	lines = append(lines, Body(Spec{
		Loaded: true, Total: s.N, Rows: rows, Sel: s.Sel, N: s.N,
		Row: func(i int, sel bool) string { return s.Row(i, sel, layout) },
	}, w)...)
	lines = append(lines, theme.Dim.Render(ansi.Truncate(s.count(), w, "…")))
	if showBox {
		lines = append(lines, s.Box(w)...)
	}
	return join(lines, h)
}

func (s Screen) count() string {
	switch {
	case !s.NoTotal:
		return fmt.Sprintf(" %d of %d %s", s.N, s.Total, Noun(s.Total, s.Noun))
	case s.More:
		return fmt.Sprintf(" %d+ %s", s.N, s.Noun)
	}
	return fmt.Sprintf(" %d %s", s.N, Noun(s.N, s.Noun))
}

// Noun is the plural noun for n, or its singular for exactly one: "packages"
// stays, "1 package"; "repositories" gives "repository".
func Noun(n int, plural string) string {
	switch {
	case n != 1:
		return plural
	case strings.HasSuffix(plural, "ies"):
		return strings.TrimSuffix(plural, "ies") + "y"
	}
	return strings.TrimSuffix(plural, "s")
}

func join(lines []string, h int) string { return strings.Join(lines[:min(len(lines), h)], "\n") }

// Empty is the text of the line shown instead of rows: while loading, and
// when there is nothing. NoMatch holds one %q for the query.
type Empty struct{ Loading, Project, Group, NoMatch string }

// State is the one line shown instead of rows: the error, "loading", or why
// the list is empty. errText renders an error for the user.
func (p *Pager[T]) State(width int, e Empty, group bool, query string, errText func(error) string) string {
	var text string
	style := theme.Dim
	switch {
	case p.Err != nil:
		text, style = "⚠ "+errText(p.Err), theme.Warn
	case !p.Loaded:
		text = e.Loading
	case query != "":
		text = fmt.Sprintf(e.NoMatch, textsafe.Text(query))
	case group:
		text = e.Group
	default:
		text = e.Project
	}
	return style.Render(ansi.Truncate(text, max(width, 0), "…"))
}

// Summary is the count and the age of the load for the shell's header:
// "214 packages · loaded 8s ago", "· stale" after a failed reload, a spinner
// while the first page loads, and "" after a first failure. total is the
// count to show: the pager's Total, or another one for a list the server does
// not count.
func (p *Pager[T]) Summary(noun string, total int, now time.Time, frame, width int) string {
	var out string
	switch {
	case !p.Loaded && p.Err == nil:
		out = theme.Accent.Render(theme.StatusIcon(model.StatusRunning, frame)) + theme.Dim.Render(" loading")
	case !p.Loaded:
		return ""
	case p.Err != nil:
		out = theme.Dim.Render(fmt.Sprintf("%d %s · ", total, Noun(total, noun))) + theme.Warn.Render("stale")
	default:
		age := textfmt.AgoSeconds(now, p.LoadedAt, "-")
		out = theme.Dim.Render(fmt.Sprintf("%d %s · loaded %s", total, Noun(total, noun), age))
	}
	return ansi.Truncate(out, max(width, 0), "")
}

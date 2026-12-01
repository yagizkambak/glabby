package packages

import (
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"gitlab.com/yagizkambak/glabby/internal/install"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/chip"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/cmdline"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/kvbox"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/listview"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/table"
	"gitlab.com/yagizkambak/glabby/internal/ui/textfmt"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

const (
	colGap = 1
	// boxLines is the detail box: two borders and six rows.
	boxLines = 8
	// chromeLines is the filter line, the header, the count line and the box.
	chromeLines = 3 + boxLines
	// legendMinWidth is the width above which the filter line shows its keys.
	legendMinWidth = 100
	none           = "-"
	// statusDefault is the status of a package that can be installed.
	statusDefault = "default"
)

// Column slots; the last but two is REF in a project and PROJECT in a group.
const (
	colType = iota
	colName
	colVersion
	colPipeline
	colWhere
	colBy
	colPublished
)

// columns returns the table columns. On narrow widths BY goes first, then REF,
// then PIPELINE; in a group PROJECT stays longer than PIPELINE. The NAME minimum
// differs so that the cut at 80 columns matches the approved frames.
func columns(group bool) []table.Column {
	cols := []table.Column{
		colType:      {Title: "TYPE", Min: 10, Priority: 10},
		colName:      {Title: "NAME", Min: 32, Flex: 1, Priority: 9},
		colVersion:   {Title: "VERSION", Min: 14, Priority: 8},
		colPipeline:  {Title: "PIPELINE", Min: 11, Priority: 4},
		colWhere:     {Title: "REF", Min: 13, Priority: 3},
		colBy:        {Title: "BY", Min: 10, Priority: 2},
		colPublished: {Title: "PUBLISHED", Min: 10, Priority: 7},
	}
	if group {
		cols[colName].Min = 24
		cols[colWhere] = table.Column{Title: "PROJECT", Min: 13, Priority: 6}
	}
	return cols
}

func (v *View) row(p model.Package, selected bool, l table.Layout) string {
	bg, _ := listview.RowStyle(selected)
	plain := bg(lipgloss.NewStyle())
	published := bg(theme.Dim).Render(textfmt.Ago(v.now(), p.CreatedAt, none, false))
	if p.Status == statusError {
		published = bg(lipgloss.NewStyle().Foreground(theme.ColorFail)).Render("✕ error")
	}
	pipeline := none
	if p.PipelineIID > 0 {
		pipeline = "#" + strconv.Itoa(p.PipelineIID)
	}
	where := bg(theme.Accent2).Render(textfmt.OrDash(p.Ref))
	if v.list.Ask.Scope.Group {
		where = plain.Render(textfmt.OrDash(textfmt.LastSegment(p.ProjectPath)))
	}
	cells := []string{
		colType:      bg(theme.Accent2).Render(textfmt.OrDash(p.Type)),
		colName:      bg(lipgloss.NewStyle().Bold(selected)).Render(textfmt.OrDash(p.Name)),
		colVersion:   plain.Render(textfmt.OrDash(p.Version)),
		colPipeline:  bg(theme.Dim).Render(pipeline),
		colWhere:     where,
		colBy:        bg(theme.Dim).Render(textfmt.OrDash(p.Author)),
		colPublished: published,
	}
	return listview.Marker(selected) + l.RowStyled(cells, colGap, plain)
}

// filterLine is the scope, type and name chips, with the keys on the right
// when there is room.
func (v *View) filterLine(width int) string {
	if v.list.Search.Active() {
		return v.list.Search.Line(width)
	}
	ask := v.list.Ask
	typ, name := chip.Render("type", "all", false), chip.Render("name", "all", false)
	if ask.Filter != "" {
		typ = chip.Render("type", ask.Filter, true)
	}
	if ask.Query != "" {
		name = chip.Render("name", textsafe.Text(ask.Query), true)
	}
	legend := chip.Legend([2]string{"S", "scope"}, [2]string{"t", "type"}, [2]string{"/", "search"})
	return chip.Line([]string{chip.Scope(ask.Scope.Group, ask.Scope.Path), typ, name}, legend, width, legendMinWidth)
}

// Summary implements ui.Summarizer: the count and the age of the load.
func (v *View) Summary(width int) string {
	p := &v.list.Pager
	return p.Summary("packages", p.Total, v.now(), v.frame, width)
}

var emptyText = listview.Empty{
	Loading: "loading packages…", Project: "no packages in this project",
	Group: "no packages in this group", NoMatch: "no packages match %q",
}

// View renders the filter line, the list, the count line and the detail box.
func (v *View) View(width, height int) string {
	if width <= 0 || height <= 0 {
		return ""
	}
	p, ask := &v.list.Pager, v.list.Ask
	return listview.Screen{
		Filter: v.filterLine(width), State: p.State(width, emptyText, ask.Scope.Group, ask.Query, ui.ErrText),
		Cols: columns(ask.Scope.Group), Gap: colGap, N: len(p.Items), Total: p.Total, Sel: v.list.Cur.Sel, Noun: "packages",
		Row:      func(i int, sel bool, l table.Layout) string { return v.row(p.Items[i], sel, l) },
		BoxLines: boxLines, Box: v.detail,
	}.Render(width, height)
}

// detail is the box of the selected package.
func (v *View) detail(width int) []string {
	p, ok := v.list.Selected()
	if !ok {
		return nil
	}
	title := lipgloss.NewStyle().Bold(true).Render(textfmt.OrDash(p.Name))
	if p.Version != "" {
		title += " " + theme.Accent.Render(textsafe.Text(p.Version))
	}
	where := kvbox.Row("tags", textfmt.OrDash(strings.Join(p.Tags, ", ")))
	if v.list.Ask.Scope.Group {
		where = kvbox.Row("project", textfmt.OrDash(p.ProjectPath))
	}
	body := []string{
		kvbox.Row("type", textfmt.OrDash(p.Type)),
		kvbox.Row("published", v.published(p)),
		kvbox.Row("status", status(p)),
		where,
		kvbox.Row("install", v.installText(p, max(width-4-kvbox.KeyWidth, 0))),
		v.actions(),
	}
	return kvbox.Box(title, body, width, boxLines)
}

// published reads "6m ago by aylin from #18402 main".
func (v *View) published(p model.Package) string {
	out := textfmt.Ago(v.now(), p.CreatedAt, none, true)
	if p.Author != "" {
		out += " by " + textsafe.Text(p.Author)
	}
	if p.PipelineIID > 0 {
		out += " from #" + strconv.Itoa(p.PipelineIID)
		if p.Ref != "" {
			out += " " + textsafe.Text(p.Ref)
		}
	}
	return out
}

// status is "✓ available" only for a package the server calls default; any
// other status is shown as the server wrote it.
func status(p model.Package) string {
	switch p.Status {
	case statusDefault:
		return theme.OK.Render("✓ available")
	case statusError:
		text := "✕ error"
		if p.StatusText != "" {
			text += ": " + textsafe.Text(p.StatusText)
		}
		return lipgloss.NewStyle().Foreground(theme.ColorFail).Render(text)
	}
	return theme.Dim.Render(textfmt.OrDash(p.Status))
}

// installText is the command row: the first form on one line with its note
// (the command is cut before the note) in room cells, or the reason there is none.
func (v *View) installText(p model.Package, room int) string {
	forms, err := install.Package(v.host, p, nil)
	switch {
	case err == nil && len(forms) > 0:
		return cmdline.Form(forms[0], room)
	case err == nil:
		return theme.Dim.Render("no install command for " + textfmt.OrDash(p.Type))
	}
	return cmdline.Problem(err, ui.ErrText(err), room)
}

// actions is the last row of the box: the keys, or why the data may be old.
func (v *View) actions() string {
	if err := v.list.Pager.Err; err != nil {
		return theme.Warn.Render("⚠ " + ui.ErrText(err))
	}
	return kvbox.Actions([2]string{"enter", "versions and files"}, [2]string{"y", "copy install"})
}

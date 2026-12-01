package registry

import (
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/chip"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/kvbox"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/listview"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/table"
	"gitlab.com/yagizkambak/glabby/internal/ui/textfmt"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

// Column slots of the repositories table.
const (
	colName = iota
	colTags
	colCleanup
	colCreated
	colUpdated
)

// cleanupIdle is the cleanup status of a repository no policy is running on.
const cleanupIdle = "unscheduled"

func repoColumns() []table.Column {
	return []table.Column{
		colName:    {Title: "REPOSITORY", Min: 24, Flex: 1, Priority: 10},
		colTags:    {Title: "TAGS", Min: 6, Priority: 8, Align: table.Right},
		colCleanup: {Title: "CLEANUP", Min: 14, Priority: 4},
		colCreated: {Title: "CREATED", Min: 16, Priority: 3},
		colUpdated: {Title: "UPDATED", Min: 8, Priority: 7},
	}
}

// repoName is the name column: the path below the project, with the project's
// own name in front in a group (the same repository name can occur twice).
func (v *View) repoName(r model.ImageRepository) string {
	if v.list.Ask.Scope.Group && r.ProjectPath != "" {
		return textfmt.LastSegment(r.ProjectPath) + "/" + r.Name
	}
	return r.Name
}

func cleanupText(c string) string {
	if c == "" || c == cleanupIdle {
		return none
	}
	return c
}

func (v *View) row(r model.ImageRepository, selected bool, l table.Layout) string {
	bg, _ := listview.RowStyle(selected)
	plain := bg(lipgloss.NewStyle())
	created := none
	if !r.CreatedAt.IsZero() {
		created = r.CreatedAt.UTC().Format("2006-01-02")
	}
	cells := []string{
		colName:    bg(lipgloss.NewStyle().Bold(selected)).Render(textfmt.OrDash(v.repoName(r))),
		colTags:    plain.Render(strconv.Itoa(max(r.Tags, 0))),
		colCleanup: bg(theme.Dim).Render(textfmt.OrDash(cleanupText(r.Cleanup))),
		colCreated: bg(theme.Dim).Render(created),
		colUpdated: bg(theme.Dim).Render(textfmt.Ago(v.now(), r.UpdatedAt, none, false)),
	}
	return listview.Marker(selected) + l.RowStyled(cells, colGap, plain)
}

// prefix is the address the repositories of this scope are pulled from, taken
// from the first loaded row so that registry_host and a port apply; "" while
// nothing is loaded.
func (v *View) prefix() string {
	items := v.list.Pager.Items
	if len(items) == 0 {
		return ""
	}
	loc := items[0].Location
	i := strings.IndexByte(loc, '/')
	if i < 0 {
		return ""
	}
	return v.deps.Context.ImageAddress(loc[:i] + "/" + strings.ToLower(v.list.Ask.Scope.Path))
}

func (v *View) filterLine(width int) string {
	if v.list.Search.Active() {
		return v.list.Search.Line(width)
	}
	ask := v.list.Ask
	chips := []string{chip.Scope(ask.Scope.Group, ask.Scope.Path)}
	if ask.Query != "" {
		chips = append(chips, chip.Render("name", textsafe.Text(ask.Query), true))
	}
	if p := v.prefix(); p != "" {
		chips = append(chips, theme.Dim.Render(textsafe.Text(p)))
	}
	legend := chip.Legend([2]string{"S", "scope"}, [2]string{"/", "search"})
	return chip.Line(chips, legend, width, legendMinWidth)
}

// total is the server's count, except under a name search: the count ignores
// the name, so only what is loaded is known.
func (v *View) total() int {
	if v.list.Ask.Query != "" {
		return len(v.list.Pager.Items)
	}
	return v.list.Pager.Total
}

// more reports that another page is known to exist.
func (v *View) more() bool {
	p := &v.list.Pager
	return p.Want(len(p.Items) - 1)
}

// Summary implements ui.Summarizer: the count and the age of the load.
func (v *View) Summary(width int) string {
	p := &v.list.Pager
	return p.Summary("repositories", v.total(), v.now(), v.frame, width)
}

var emptyText = listview.Empty{
	Loading: "loading repositories…", Project: "no image repositories in this project",
	Group: "no image repositories in this group", NoMatch: "no image repositories match %q",
}

// View renders the filter line, the list, the count line and the detail box.
func (v *View) View(width, height int) string {
	if width <= 0 || height <= 0 {
		return ""
	}
	p, ask := &v.list.Pager, v.list.Ask
	return listview.Screen{
		Filter: v.filterLine(width), State: p.State(width, emptyText, ask.Scope.Group, ask.Query, errText),
		Cols: repoColumns(), Gap: colGap, N: len(p.Items), Total: p.Total, NoTotal: ask.Query != "", More: v.more(), Sel: v.list.Cur.Sel, Noun: "repositories",
		Row:      func(i int, sel bool, l table.Layout) string { return v.row(p.Items[i], sel, l) },
		BoxLines: boxLines, Box: v.detail,
	}.Render(width, height)
}

// detail is the box of the selected repository.
func (v *View) detail(width int) []string {
	r, ok := v.list.Selected()
	if !ok {
		return nil
	}
	title := lipgloss.NewStyle().Bold(true).Render(textfmt.OrDash(r.Name))
	last := kvbox.Actions([2]string{"enter", "tags"})
	if err := v.list.Pager.Err; err != nil {
		last = theme.Warn.Render("⚠ " + errText(err))
	}
	body := []string{
		kvbox.Row("image", textfmt.OrDash(v.deps.Context.ImageAddress(r.Location))),
		kvbox.Row("tags", strconv.Itoa(max(r.Tags, 0))),
		kvbox.Row("cleanup", textfmt.OrDash(cleanupText(r.Cleanup))),
		kvbox.Row("updated", textfmt.Ago(v.now(), r.UpdatedAt, none, true)),
		"",
		last,
	}
	return kvbox.Box(title, body, width, boxLines)
}

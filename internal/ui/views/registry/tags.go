package registry

import (
	"context"
	"errors"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/gitlab"
	"gitlab.com/yagizkambak/glabby/internal/install"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/poller"
	"gitlab.com/yagizkambak/glabby/internal/telemetry"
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

// sortName is the Ask.Filter of the by-name order; "" is newest first.
const sortName = "name"

// digestShown is how many hex characters of a digest the table shows.
const digestShown = 12

// Column slots of the tags table.
const (
	tcolTag = iota
	tcolDigest
	tcolSame
	tcolKind
	tcolSize
	tcolRevision
	tcolPublished
)

func tagColumns() []table.Column {
	return []table.Column{
		tcolTag:       {Title: "TAG", Min: 20, Flex: 1, Priority: 10},
		tcolDigest:    {Title: "DIGEST", Min: digestShown + 1, Priority: 9},
		tcolSame:      {Title: "", Min: 3, Priority: 9},
		tcolKind:      {Title: "KIND", Min: 12, Priority: 5},
		tcolSize:      {Title: "SIZE", Min: 10, Priority: 6, Align: table.Right},
		tcolRevision:  {Title: "REVISION", Min: 12, Priority: 3},
		tcolPublished: {Title: "PUBLISHED", Min: 9, Priority: 7},
	}
}

// Tags is the tags screen of one image repository.
type Tags struct {
	deps    ui.Deps
	now     func() time.Time
	repo    model.ImageRepository
	scope   model.Scope // what the repositories were listed for; the pull address must lie inside it
	address string      // what people pull from: the repository's location through registry_host
	// list's Ask.Filter is the order ("" newest, "name") and Ask.Query the name searched.
	list  listview.Paged[model.ImageTag]
	frame int
}

var (
	_ ui.View          = (*Tags)(nil)
	_ ui.InputCapturer = (*Tags)(nil)
	_ ui.Summarizer    = (*Tags)(nil)
)

func newTags(d ui.Deps, repo model.ImageRepository, now func() time.Time) *Tags {
	t := &Tags{deps: d, now: now, repo: repo, scope: model.Scope{Path: d.Project}, address: d.Context.ImageAddress(repo.Location)}
	t.list = listview.Paged[model.ImageTag]{
		Ask: listview.Ask{Key: "tags:" + d.Context.Name + ":" + repo.ID},
		ID:  func(g model.ImageTag) string { return g.Name },
		Fetch: func(ctx context.Context, a listview.Ask, after string) (model.Page[model.ImageTag], error) {
			return d.Client.ListImageTags(ctx, repo.ID, gitlab.ListTagsOptions{Name: a.Query, After: after, ByName: a.Filter == sortName})
		},
	}
	return t
}

// Init requests the first page.
func (t *Tags) Init() tea.Cmd { return t.list.Load() }

// Title is the crumb label.
func (t *Tags) Title() string { return textsafe.Ident(t.repoName()) }

// Subscriptions is nil: the list is loaded on demand, never polled.
func (t *Tags) Subscriptions() []poller.Job { return nil }

// CapturingInput reports whether the search box has focus.
func (t *Tags) CapturingInput() bool { return t.list.Search.Active() }

// Hints lists the keys for the hints bar; the lowest Prio goes first on a narrow terminal.
func (t *Tags) Hints() []ui.Hint {
	if t.list.Search.Active() {
		return ui.SearchHints()
	}
	return []ui.Hint{
		{Key: "j/k", Label: "move", Prio: 6},
		{Key: "y", Label: "copy pull", Prio: 7},
		{Key: "Y", Label: "copy digest", Prio: 5},
		{Key: "s", Label: "sort", Prio: 4},
		{Key: "/", Label: "search", Prio: 3},
		{Key: "r", Label: "refresh", Prio: 2},
	}
}

func (t *Tags) repoName() string {
	if t.repo.Name == "" {
		return textfmt.LastSegment(t.repo.ProjectPath)
	}
	return t.repo.Name
}

// Update handles pages, ticks and keys.
func (t *Tags) Update(msg tea.Msg) (ui.View, tea.Cmd) {
	switch m := msg.(type) {
	case listview.PageMsg[model.ImageTag]:
		cmd, _, _ := t.list.Apply(m, t.now())
		return t, cmd
	case ui.TickMsg:
		t.frame = m.Frame
	case tea.KeyMsg:
		return t, t.onKey(m)
	}
	return t, nil
}

func (t *Tags) onKey(m tea.KeyMsg) tea.Cmd {
	if cmd, handled := t.list.Key(m, pageStep); handled {
		return cmd
	}
	switch m.String() {
	case "s":
		if t.list.Ask.Filter == sortName {
			return t.list.SetFilter("")
		}
		return t.list.SetFilter(sortName)
	case "y":
		return t.copyPull(false)
	case "Y":
		return t.copyPull(true)
	}
	return nil
}

// pulls are the two docker pull commands of tag g; byDigest is "" without a digest.
func (t *Tags) pulls(g model.ImageTag) (byTag, byDigest string, err error) {
	if !inside(t.repo.Location, t.scope, t.repo.ProjectPath) {
		return "", "", errOutside
	}
	return install.Image(t.address, g)
}

// copyPull copies the pull command by tag or by digest of the selected tag.
// Copying is a read: it works with a read-only token.
func (t *Tags) copyPull(digest bool) tea.Cmd {
	g, ok := t.list.Selected()
	if !ok {
		return nil
	}
	byTag, byDigest, err := t.pulls(g)
	switch {
	case err != nil:
		return ui.Toast(ui.ErrText(err))
	case !digest:
		return ui.CopyAction(telemetry.ActionCopyText, t.deps.Clipboard, byTag, "copied docker pull")
	case byDigest == "":
		return ui.Toast("no digest")
	}
	return ui.CopyAction(telemetry.ActionCopyText, t.deps.Clipboard, byDigest, "copied docker pull by digest")
}

func shortDigest(d string) string {
	return ansi.Truncate(textsafe.Text(strings.TrimPrefix(d, "sha256:")), digestShown, "")
}

func (t *Tags) row(g model.ImageTag, selected bool, l table.Layout) string {
	bg, _ := listview.RowStyle(selected)
	plain := bg(lipgloss.NewStyle())
	digest, same := none, ""
	if g.Digest != "" {
		digest = shortDigest(g.Digest)
		if sel, ok := t.list.Selected(); ok && !selected && sel.Digest == g.Digest {
			same = "="
		}
	}
	cells := []string{
		tcolTag:       bg(lipgloss.NewStyle().Bold(selected)).Render(textfmt.OrDash(g.Name)),
		tcolDigest:    bg(theme.Dim).Render(digest),
		tcolSame:      bg(theme.Info).Render(same),
		tcolKind:      bg(theme.Accent2).Render(textfmt.OrDash(g.Kind)),
		tcolSize:      plain.Render(textfmt.Bytes(g.Size)),
		tcolRevision:  bg(theme.Dim).Render(textfmt.OrDash(g.Revision)),
		tcolPublished: bg(theme.Dim).Render(textfmt.Ago(t.now(), g.PublishedAt, none, false)),
	}
	return listview.Marker(selected) + l.RowStyled(cells, colGap, plain)
}

func (t *Tags) filterLine(width int) string {
	if t.list.Search.Active() {
		return t.list.Search.Line(width)
	}
	ask := t.list.Ask
	order := chip.Render("sort", "newest", false)
	if ask.Filter == sortName {
		order = chip.Render("sort", "name", true)
	}
	name := chip.Render("name", "all", false)
	if ask.Query != "" {
		name = chip.Render("name", textsafe.Text(ask.Query), true)
	}
	legend := chip.Legend([2]string{"s", "sort"}, [2]string{"/", "search"})
	return chip.Line([]string{order, name}, legend, width, legendMinWidth)
}

// total is the tag count of the repository, never below what is loaded: the
// tags query has no count of its own.
func (t *Tags) total() int {
	if t.list.Ask.Query != "" {
		return len(t.list.Pager.Items) // the count ignores the name searched
	}
	return max(t.repo.Tags, len(t.list.Pager.Items))
}

// more reports that another page is known to exist, for a repository whose
// tag count is not known.
func (t *Tags) more() bool {
	p := &t.list.Pager
	return p.Want(len(p.Items) - 1)
}

// Summary implements ui.Summarizer: the count and the age of the load.
func (t *Tags) Summary(width int) string {
	return t.list.Pager.Summary("tags", t.total(), t.now(), t.frame, width)
}

var tagsEmpty = listview.Empty{Loading: "loading tags…", Project: "no tags", Group: "no tags", NoMatch: "no tags match %q"}

// View renders the filter line, the list, the count line and the detail box.
func (t *Tags) View(width, height int) string {
	if width <= 0 || height <= 0 {
		return ""
	}
	p, ask := &t.list.Pager, t.list.Ask
	return listview.Screen{
		Filter: t.filterLine(width), State: p.State(width, tagsEmpty, false, ask.Query, errText),
		Cols: tagColumns(), Gap: colGap, N: len(p.Items), Total: t.total(), NoTotal: t.repo.Tags <= 0 || ask.Query != "", More: t.more(), Sel: t.list.Cur.Sel, Noun: "tags",
		Row:      func(i int, sel bool, l table.Layout) string { return t.row(p.Items[i], sel, l) },
		BoxLines: boxLines, Box: t.detail,
	}.Render(width, height)
}

// detail is the box of the selected tag.
func (t *Tags) detail(width int) []string {
	g, ok := t.list.Selected()
	if !ok {
		return nil
	}
	title := lipgloss.NewStyle().Bold(true).Render(textfmt.OrDash(g.Name))
	if g.Kind != "" && g.Kind != none {
		title += "  " + theme.Dim.Render(textsafe.Text(g.Kind))
	}
	room := max(width-4-kvbox.KeyWidth, 0)
	byTag, byDigest, err := t.pulls(g)
	digestRow := theme.Dim.Render("no digest")
	if g.Digest != "" {
		digestRow = ansi.Truncate(textfmt.OrDash(g.Digest), room, "…")
	}
	tagRow, shaRow := cmdline.Line(byTag, "", room), theme.Dim.Render("no digest")
	if byDigest != "" {
		shaRow = cmdline.Line(byDigest, "", room)
	}
	if err != nil {
		tagRow = cmdline.Problem(err, ui.ErrText(err), room)
		if errors.Is(err, errOutside) {
			tagRow = theme.Warn.Render("⚠ " + err.Error())
		}
		shaRow = tagRow
	}
	last := kvbox.Actions([2]string{"y", "copy pull by tag"}, [2]string{"Y", "copy pull by digest"})
	if perr := t.list.Pager.Err; perr != nil {
		last = theme.Warn.Render("⚠ " + errText(perr))
	}
	body := []string{
		kvbox.Row("digest", digestRow), kvbox.Row("by tag", tagRow), kvbox.Row("by digest", shaRow), "", last,
	}
	return kvbox.Box(title, body, width, boxLines)
}

// Package packages is the :packages module: the packages of the project or of
// its group, with the install command of the selected one. Everything loads
// once, a page at a time; nothing is polled.
package packages

import (
	"context"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/gitlab"
	"gitlab.com/yagizkambak/glabby/internal/install"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/poller"
	"gitlab.com/yagizkambak/glabby/internal/telemetry"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/listview"
)

// pageStep is how far pgup and pgdown move.
const pageStep = 10

// notInGroupText is the toast of S in a project without a group.
const notInGroupText = "project is not in a group"

// statusError is the status of a package whose upload failed.
const statusError = "error"

// Module is the palette entry for the packages view.
func Module() ui.Module {
	return ui.Module{
		Name: "packages", Alias: "pkg", Description: "Package registry: install commands", NeedsProject: true,
		New: func(d ui.Deps) ui.View { return newView(d, time.Now) },
	}
}

// View is the packages screen.
type View struct {
	deps ui.Deps
	now  func() time.Time
	host string
	// list holds the rows, the cursor and the search box. Its Ask.Filter is
	// the package type ("" is all) and Ask.Query the name the rows were asked with.
	list listview.Paged[model.Package]
	// seen holds the package types met in this scope, for the type cycle.
	seen  map[string]bool
	frame int
}

var (
	_ ui.View          = (*View)(nil)
	_ ui.InputCapturer = (*View)(nil)
	_ ui.Summarizer    = (*View)(nil)
)

func newView(d ui.Deps, now func() time.Time) *View {
	v := &View{deps: d, now: now, host: config.NormalizeHost(d.Context.Host), seen: map[string]bool{}}
	v.list = listview.Paged[model.Package]{
		Ask:     listview.Ask{Key: "packages:" + d.Context.Name + ":" + d.Project, Scope: model.Scope{Path: d.Project}},
		ID:      func(p model.Package) string { return p.ID },
		Fetch:   v.fetch,
		OnScope: v.newScope,
	}
	return v
}

// fetch asks for one page.
func (v *View) fetch(ctx context.Context, a listview.Ask, after string) (model.Page[model.Package], error) {
	return v.deps.Client.ListPackages(ctx, a.Scope, gitlab.ListPackagesOptions{Type: a.Filter, Name: a.Query, After: after})
}

// newScope forgets the types seen so far; the undo brings them back when the
// old scope returns.
func (v *View) newScope() func() {
	old := v.seen
	v.seen = map[string]bool{}
	return func() { v.seen = old }
}

// Init requests the first page.
func (v *View) Init() tea.Cmd { return v.list.Load() }

// Title is the crumb label.
func (v *View) Title() string { return "packages" }

// Subscriptions is nil: the list is loaded on demand, never polled.
func (v *View) Subscriptions() []poller.Job { return nil }

// CapturingInput reports whether the search box has focus.
func (v *View) CapturingInput() bool { return v.list.Search.Active() }

// Hints lists the keys for the hints bar; the lowest Prio goes first on a narrow terminal.
func (v *View) Hints() []ui.Hint {
	if v.list.Search.Active() {
		return ui.SearchHints()
	}
	return []ui.Hint{
		{Key: "j/k", Label: "move", Prio: 6},
		{Key: "enter", Label: "versions and files", Prio: 2},
		{Key: "y", Label: "copy install", Prio: 7},
		{Key: "S", Label: "scope", Prio: 5},
		{Key: "t", Label: "type", Prio: 4},
		{Key: "/", Label: "search", Prio: 3},
		{Key: "r", Label: "refresh", Prio: 2},
	}
}

// Update handles pages, ticks and keys.
func (v *View) Update(msg tea.Msg) (ui.View, tea.Cmd) {
	switch m := msg.(type) {
	case listview.PageMsg[model.Package]:
		return v, v.onPage(m)
	case ui.TickMsg:
		v.frame = m.Frame
	case tea.KeyMsg:
		return v, v.onKey(m)
	}
	return v, nil
}

// onPage stores an answer. A "not found" for the group of a personal
// namespace brings the project list back.
func (v *View) onPage(m listview.PageMsg[model.Package]) tea.Cmd {
	cmd, applied, notInGroup := v.list.Apply(m, v.now())
	if notInGroup {
		return tea.Batch(ui.Toast(notInGroupText), cmd)
	}
	if applied {
		for _, p := range m.Page.Items {
			v.seen[p.Type] = true
		}
	}
	return cmd
}

func (v *View) onKey(m tea.KeyMsg) tea.Cmd {
	if cmd, handled := v.list.Key(m, pageStep); handled {
		return cmd
	}
	switch m.String() {
	case "S":
		return v.toggleScope()
	case "t":
		return v.cycleType()
	case "y":
		return v.copyInstall()
	case "enter":
		return v.openPackage()
	}
	return nil
}

// openPackage pushes the package screen of the selected row.
func (v *View) openPackage() tea.Cmd {
	p, ok := v.list.Selected()
	if !ok {
		return nil
	}
	d := newDetail(v.deps, p, v.now)
	return func() tea.Msg { return ui.PushMsg{View: d} }
}

// copyInstall copies the first install form of the selected package.
func (v *View) copyInstall() tea.Cmd {
	p, ok := v.list.Selected()
	if !ok {
		return nil
	}
	if p.Status == statusError {
		return ui.Toast("package has an error")
	}
	forms, err := install.Package(v.host, p, nil)
	if err != nil {
		return ui.Toast(ui.ErrText(err))
	}
	return ui.CopyAction(telemetry.ActionCopyText, v.deps.Clipboard, forms[0].Text, copiedText(forms[0]))
}

// copiedText is the toast of a copied install form: the note rides along, so
// a registry hint is not lost when the row had no room for it.
func copiedText(f install.Form) string {
	if n := textsafe.Text(f.Note); n != "" {
		return "copied install command · " + n
	}
	return "copied install command"
}

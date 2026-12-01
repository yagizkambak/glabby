// Package registry is the :registry module: the image repositories of the
// project or of its group, and the tags of one repository, with the docker
// pull command of the selected tag. Everything loads once, a page at a time;
// nothing is polled.
package registry

import (
	"context"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/poller"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/listview"
)

// pageStep is how far pgup and pgdown move.
const pageStep = 10

// notInGroupText is the toast of S in a project without a group.
const notInGroupText = "project is not in a group"

// Module is the palette entry for the registry view.
func Module() ui.Module {
	return ui.Module{
		Name: "registry", Alias: "cr", Description: "Container registry: images and tags", NeedsProject: true,
		New: func(d ui.Deps) ui.View { return newView(d, time.Now) },
	}
}

// View is the repositories screen.
type View struct {
	deps ui.Deps
	now  func() time.Time
	// list holds the rows, the cursor and the search box. Its Ask.Query is
	// the name the rows were asked with; Ask.Filter is unused.
	list  listview.Paged[model.ImageRepository]
	frame int
}

var (
	_ ui.View          = (*View)(nil)
	_ ui.InputCapturer = (*View)(nil)
	_ ui.Summarizer    = (*View)(nil)
)

func newView(d ui.Deps, now func() time.Time) *View {
	v := &View{deps: d, now: now}
	v.list = listview.Paged[model.ImageRepository]{
		Ask: listview.Ask{Key: "registry:" + d.Context.Name + ":" + d.Project, Scope: model.Scope{Path: d.Project}},
		ID:  func(r model.ImageRepository) string { return r.ID },
		Fetch: func(ctx context.Context, a listview.Ask, after string) (model.Page[model.ImageRepository], error) {
			return d.Client.ListImageRepositories(ctx, a.Scope, a.Query, after)
		},
	}
	return v
}

// Init requests the first page.
func (v *View) Init() tea.Cmd { return v.list.Load() }

// Title is the crumb label.
func (v *View) Title() string { return "registry" }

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
		{Key: "enter", Label: "tags", Prio: 7},
		{Key: "S", Label: "scope", Prio: 5},
		{Key: "/", Label: "search", Prio: 3},
		{Key: "r", Label: "refresh", Prio: 2},
	}
}

// Update handles pages, ticks and keys.
func (v *View) Update(msg tea.Msg) (ui.View, tea.Cmd) {
	switch m := msg.(type) {
	case listview.PageMsg[model.ImageRepository]:
		cmd, _, notInGroup := v.list.Apply(m, v.now())
		if notInGroup {
			return v, tea.Batch(ui.Toast(notInGroupText), cmd)
		}
		return v, cmd
	case ui.TickMsg:
		v.frame = m.Frame
	case tea.KeyMsg:
		return v, v.onKey(m)
	}
	return v, nil
}

func (v *View) onKey(m tea.KeyMsg) tea.Cmd {
	if cmd, handled := v.list.Key(m, pageStep); handled {
		return cmd
	}
	switch m.String() {
	case "S":
		cmd, ok := v.list.ToggleScope(v.deps.Project)
		if !ok {
			return ui.Toast(notInGroupText)
		}
		return cmd
	case "enter":
		r, ok := v.list.Selected()
		if !ok {
			return nil
		}
		t := newTags(v.deps, r, v.now)
		t.scope = v.list.Ask.Scope
		return func() tea.Msg { return ui.PushMsg{View: t} }
	}
	return nil
}

// Package contexts is the :contexts (:ctx) module: switch the active GitLab context.
package contexts

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/poller"
	"gitlab.com/yagizkambak/glabby/internal/textsafe"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/listview"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/table"
	"gitlab.com/yagizkambak/glabby/internal/ui/textfmt"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

const (
	colGap = 1
	// chrome: top line, header and count line.
	chromeLines = 3
)

const (
	colCurrent = iota
	colName
	colHost
	colProject
)

func columns() []table.Column {
	return []table.Column{
		colCurrent: {Title: "CURRENT", Min: 7, Priority: 10},
		colName:    {Title: "NAME", Min: 12, Flex: 1, Priority: 10},
		colHost:    {Title: "HOST", Min: 16, Flex: 2, Priority: 8},
		colProject: {Title: "PROJECT", Min: 16, Flex: 3, Priority: 5},
	}
}

// Module is the palette entry for the context switcher.
func Module() ui.Module {
	return ui.Module{
		Name: "contexts", Alias: "ctx", Description: "Switch context",
		New: func(d ui.Deps) ui.View { return &View{deps: d} },
	}
}

type loadedMsg struct {
	items []config.Context
	err   error
	warn  error // validation problem; the contexts are still listed
}

// View lists configured contexts and lets the user switch or save the default.
type View struct {
	deps   ui.Deps
	items  []config.Context
	loaded bool
	err    error
	cur    listview.Cursor
	width  int
	height int
}

var _ ui.View = (*View)(nil)

func (v *View) load() tea.Cmd {
	cfgPath := v.deps.ConfigPath
	return func() tea.Msg {
		if cfgPath == "" {
			return loadedMsg{err: fmt.Errorf("no config file")}
		}
		cfg, err := config.LoadLenient(cfgPath)
		if err != nil {
			return loadedMsg{err: err}
		}
		return loadedMsg{items: cfg.Contexts, warn: cfg.Validate(cfgPath)}
	}
}

// Init loads the contexts file in a one-off command.
func (v *View) Init() tea.Cmd { return v.load() }

// Title is the crumb label.
func (v *View) Title() string { return "contexts" }

// Hints lists the keys for the hints bar.
func (v *View) Hints() []ui.Hint {
	return []ui.Hint{
		{Key: "j/k", Label: "move"},
		{Key: "enter", Label: "switch"},
		{Key: "s", Label: "save current"},
		{Key: "r", Label: "reload"},
	}
}

// Subscriptions is empty: contexts are read on demand, never polled.
func (v *View) Subscriptions() []poller.Job { return nil }

// Update handles config loads, resizes and navigation keys.
func (v *View) Update(msg tea.Msg) (ui.View, tea.Cmd) {
	switch m := msg.(type) {
	case loadedMsg:
		v.loaded, v.err = true, m.err
		if m.err != nil {
			if len(v.items) > 0 {
				msg := "could not reload: " + ui.ErrText(m.err)
				return v, func() tea.Msg { return ui.ToastMsg{Text: msg} }
			}
			return v, nil
		}
		v.items = m.items
		v.cur.Clamp(len(v.items))
		if m.warn != nil {
			msg := ui.ErrText(m.warn)
			return v, func() tea.Msg { return ui.ToastMsg{Text: msg} }
		}
	case ui.ResizeMsg:
		v.width, v.height = m.Width, m.Height
	case tea.KeyMsg:
		return v, v.key(m)
	}
	return v, nil
}

func (v *View) key(m tea.KeyMsg) tea.Cmd {
	if v.cur.Move(m.String(), len(v.items), 0) {
		return nil
	}
	switch m.String() {
	case "r":
		return v.load()
	case "enter":
		return v.activate()
	case "s":
		return v.saveCurrent()
	}
	return nil
}

func (v *View) selected() (config.Context, bool) {
	if v.cur.Sel < 0 || v.cur.Sel >= len(v.items) {
		return config.Context{}, false
	}
	return v.items[v.cur.Sel], true
}

func (v *View) activate() tea.Cmd {
	cx, ok := v.selected()
	if !ok {
		return nil
	}
	name := cx.Name
	return func() tea.Msg { return ui.SwitchContextMsg{Name: name} }
}

func (v *View) saveCurrent() tea.Cmd {
	cx, ok := v.selected()
	if !ok {
		return nil
	}
	cfgPath, name := v.deps.ConfigPath, cx.Name
	return func() tea.Msg {
		if cfgPath == "" {
			return ui.ToastMsg{Text: "no config file to save to"}
		}
		if err := config.Update(cfgPath, func(cfg *config.Config) error { return cfg.Use(name) }); err != nil {
			return ui.ToastMsg{Text: ui.ErrText(err)}
		}
		return ui.ToastMsg{Text: "saved as current context"}
	}
}

func (v *View) cells(cx config.Context, bg func(lipgloss.Style) lipgloss.Style) []string {
	plain := bg(lipgloss.NewStyle())
	cur := ""
	if cx.Name == v.deps.Context.Name {
		cur = bg(theme.Accent).Render("*")
	}
	proj := cx.Project
	if proj == "" {
		proj = "-"
	}
	return []string{
		colCurrent: cur,
		colName:    plain.Render(textsafe.Ident(cx.Name)),
		colHost:    bg(theme.Dim).Render(cx.HostLabel()),
		colProject: bg(theme.Dim).Render(textsafe.Ident(proj)),
	}
}

func (v *View) row(cx config.Context, selected bool, l table.Layout) string {
	bg, marker := listview.RowStyle(selected)
	return bg(theme.Accent).Render(marker) + l.RowStyled(v.cells(cx, bg), colGap, bg(lipgloss.NewStyle()))
}

// View renders the context table.
func (v *View) View(width, height int) string {
	cols := columns()
	layout := table.Compute(cols, max(width-listview.MarkerWidth, 0), colGap)
	top := textfmt.Fit(theme.Dim.Render("switch context   enter switch · s save as current"), width)
	lines := []string{top, listview.Header(layout, cols, width)}
	lines = append(lines, listview.Body(listview.Spec{
		// A failed reload keeps the old rows, so the error only replaces them
		// when there is nothing to show.
		Loaded: v.loaded && (v.err == nil || len(v.items) > 0), Err: v.err, ErrText: ui.ErrText,
		What: "contexts", Empty: "no contexts configured",
		Total: len(v.items), Rows: max(height-chromeLines, 0), Sel: v.cur.Sel, N: len(v.items),
		Row: func(i int, sel bool) string { return v.row(v.items[i], sel, layout) },
	}, width)...)
	lines = append(lines, theme.Dim.Render(ansi.Truncate(fmt.Sprintf("%d contexts", len(v.items)), width, "…")))
	if len(lines) > height {
		lines = lines[:max(height, 0)]
	}
	return strings.Join(lines, "\n")
}

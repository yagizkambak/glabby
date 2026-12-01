// Package themes is the :theme (:th) module: pick and preview the colour theme.
package themes

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/poller"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

const (
	nameWidth   = 20
	chromeLines = 2 // top line and footer line
)

// Module is the palette entry for the theme picker.
func Module() ui.Module {
	return ui.Module{
		Name: "theme", Alias: "th", Description: "Pick a colour theme",
		New: func(d ui.Deps) ui.View {
			names := theme.Names()
			orig := theme.Current()
			v := &View{deps: d, names: names, orig: orig}
			for i, n := range names {
				if n == orig {
					v.sel = i
				}
			}
			return v
		},
	}
}

// View lists the themes; moving the selection previews it.
type View struct {
	deps          ui.Deps
	names         []string
	orig          string // theme active when the picker opened
	sel           int
	width, height int
}

var _ ui.View = (*View)(nil)

// Init has nothing to load.
func (v *View) Init() tea.Cmd { return nil }

// Title is the crumb label.
func (v *View) Title() string { return "themes" }

// Hints lists the keys for the hints bar.
func (v *View) Hints() []ui.Hint {
	return []ui.Hint{
		{Key: "j/k", Label: "preview"},
		{Key: "enter", Label: "keep"},
		{Key: "s", Label: "save"},
		{Key: "esc", Label: "revert+back"},
	}
}

// Subscriptions is empty: themes are local, never polled.
func (v *View) Subscriptions() []poller.Job { return nil }

// Update handles resizes and keys. Apply runs here, on the Bubble Tea goroutine.
func (v *View) Update(msg tea.Msg) (ui.View, tea.Cmd) {
	switch m := msg.(type) {
	case ui.ResizeMsg:
		v.width, v.height = m.Width, m.Height
	case tea.KeyMsg:
		return v, v.key(m)
	}
	return v, nil
}

func back() tea.Msg { return ui.BackMsg{} }

func (v *View) move(to int) {
	v.sel = max(min(to, len(v.names)-1), 0)
	_ = theme.Apply(v.names[v.sel]) // names come from theme.Names, so this cannot fail
}

func (v *View) key(m tea.KeyMsg) tea.Cmd {
	switch m.String() {
	case "j", "down":
		v.move(v.sel + 1)
	case "k", "up":
		v.move(v.sel - 1)
	case "g", "home":
		v.move(0)
	case "G", "end":
		v.move(len(v.names) - 1)
	case "enter":
		return back
	case "esc":
		_ = theme.Apply(v.orig)
		return back
	case "s":
		return tea.Batch(v.save(v.names[v.sel]), back)
	}
	return nil
}

func (v *View) save(name string) tea.Cmd {
	path := v.deps.ConfigPath
	return func() tea.Msg {
		if path == "" {
			return ui.ToastMsg{Text: "no config file to save to"}
		}
		err := config.Update(path, func(cfg *config.Config) error {
			cfg.Theme = name
			return nil
		})
		if err != nil {
			return ui.ToastMsg{Text: ui.ErrText(err)}
		}
		return ui.ToastMsg{Text: "theme " + name + " saved"}
	}
}

func fit(s string, width int) string {
	w := ansi.StringWidth(s)
	if w > width {
		return ansi.Truncate(s, width, "")
	}
	return s + strings.Repeat(" ", width-w)
}

func swatch(p theme.Palette, selected bool) string {
	st := lipgloss.NewStyle()
	if selected {
		st = st.Background(theme.ColorSelected)
	}
	var b strings.Builder
	for _, c := range []lipgloss.Color{p.Accent, p.Accent2, p.Ctx, p.OK, p.Fail, p.Running, p.Manual, p.Pending} {
		b.WriteString(st.Foreground(c).Render("██"))
	}
	return b.String()
}

func (v *View) row(i, width int) string {
	selected := i == v.sel
	bg := func(s lipgloss.Style) lipgloss.Style {
		if selected {
			return s.Background(theme.ColorSelected)
		}
		return s
	}
	name := v.names[i]
	p, _ := theme.Lookup(name)
	marker, cur := "  ", "  "
	if selected {
		marker = "▌ "
	}
	if name == v.orig {
		cur = "* "
	}
	line := bg(theme.Accent).Render(marker) + bg(theme.Accent).Render(cur) +
		bg(lipgloss.NewStyle()).Render(fit(name, nameWidth)) + bg(lipgloss.NewStyle()).Render(" ") + swatch(p, selected)
	return fit(line, width)
}

// View renders the theme list.
func (v *View) View(width, height int) string {
	lines := []string{fit(theme.Dim.Render("colour theme   j/k preview · enter keep · s save · esc revert"), width)}
	visible := max(height-chromeLines, 0)
	off := max(v.sel-visible+1, 0)
	for i := off; i < len(v.names) && len(lines)-1 < visible; i++ {
		lines = append(lines, v.row(i, width))
	}
	for len(lines)-1 < visible {
		lines = append(lines, "")
	}
	lines = append(lines, theme.Dim.Render(ansi.Truncate("marked row = theme restored by esc", width, "")))
	if len(lines) > height {
		lines = lines[:max(height, 0)]
	}
	return strings.Join(lines, "\n")
}

// Package theme holds the selectable colour palettes and status icons shared
// by every view. Apply changes package-level state: call it only on the Bubble
// Tea goroutine (in Update) or before the program starts.
package theme

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"gitlab.com/yagizkambak/glabby/internal/model"
)

// Palette is one selectable colour theme. Colours are #rrggbb strings.
type Palette struct {
	Name string
	Accent, Accent2, Dim, Selected, Border, OnAccent, Ctx, Info,
	OK, Fail, Running, Manual, Pending lipgloss.Color
}

// Default is the name of the built-in theme.
const Default = "charcoal-orange"

// Alias is accepted wherever a theme name is and means Default. It is resolved
// by canonical only and never listed by Names.
const Alias = "default"

// canonical maps the alias to Default and returns other names as is.
func canonical(name string) string {
	if name == Alias {
		return Default
	}
	return name
}

// Active palette colours. They change in Apply, so read them at render time
// and never capture them in package-level variables elsewhere.
var (
	ColorAccent   lipgloss.Color
	ColorAccent2  lipgloss.Color
	ColorDim      lipgloss.Color
	ColorSelected lipgloss.Color
	ColorBorder   lipgloss.Color
	ColorOnAccent lipgloss.Color
	ColorCtx      lipgloss.Color
	ColorInfo     lipgloss.Color
	ColorOK       lipgloss.Color
	ColorFail     lipgloss.Color
	ColorRunning  lipgloss.Color
	ColorManual   lipgloss.Color
	ColorPending  lipgloss.Color
)

// Shared styles, rebuilt by Apply.
var (
	Accent   lipgloss.Style
	Accent2  lipgloss.Style
	Dim      lipgloss.Style
	Key      lipgloss.Style
	Selected lipgloss.Style
	Border   lipgloss.Style
	Badge    lipgloss.Style
	CtxBadge lipgloss.Style
	Info     lipgloss.Style
	OK       lipgloss.Style
	Warn     lipgloss.Style
)

var current = Default

func init() { _ = Apply(Default) }

// Names returns the theme names, the default first.
func Names() []string {
	out := make([]string, len(palettes))
	for i, p := range palettes {
		out[i] = p.Name
	}
	return out
}

// Lookup returns the palette called name; the alias finds the default one.
func Lookup(name string) (Palette, bool) {
	name = canonical(name)
	for _, p := range palettes {
		if p.Name == name {
			return p, true
		}
	}
	return Palette{}, false
}

// Current returns the name of the active theme.
func Current() string { return current }

// Apply activates a theme ("" and "default" mean Default) and rebuilds the shared styles.
// It must only run on the Bubble Tea goroutine (in Update) or before the
// program starts: the colour vars are not synchronised.
func Apply(name string) error {
	if name == "" {
		name = Alias
	}
	p, ok := Lookup(name)
	if !ok {
		return fmt.Errorf("unknown theme %q (valid: %s)", name, strings.Join(Names(), ", "))
	}
	current = p.Name
	ColorAccent, ColorAccent2, ColorDim, ColorSelected, ColorBorder = p.Accent, p.Accent2, p.Dim, p.Selected, p.Border
	ColorOnAccent, ColorCtx, ColorInfo = p.OnAccent, p.Ctx, p.Info
	ColorOK, ColorFail, ColorRunning, ColorManual, ColorPending = p.OK, p.Fail, p.Running, p.Manual, p.Pending

	Accent = lipgloss.NewStyle().Foreground(ColorAccent)
	Accent2 = lipgloss.NewStyle().Foreground(ColorAccent2)
	Dim = lipgloss.NewStyle().Foreground(ColorDim)
	Key = lipgloss.NewStyle().Foreground(ColorAccent).Bold(true)
	Selected = lipgloss.NewStyle().Background(ColorSelected)
	Border = lipgloss.NewStyle().Foreground(ColorBorder)
	Badge = lipgloss.NewStyle().Background(ColorAccent).Foreground(ColorOnAccent).Bold(true)
	CtxBadge = lipgloss.NewStyle().Background(ColorCtx).Foreground(ColorOnAccent).Bold(true)
	Info = lipgloss.NewStyle().Foreground(ColorInfo)
	OK = lipgloss.NewStyle().Foreground(ColorOK)
	Warn = lipgloss.NewStyle().Foreground(ColorPending)
	return nil
}

const spinner = "◐◓◑◒"

// StatusIcon returns the glyph for a status; spinnerFrame animates running.
func StatusIcon(s model.Status, spinnerFrame int) string {
	switch s {
	case model.StatusSuccess:
		return "✓"
	case model.StatusFailed:
		return "✕"
	case model.StatusRunning:
		r := []rune(spinner)
		if spinnerFrame < 0 {
			spinnerFrame = -spinnerFrame
		}
		return string(r[spinnerFrame%len(r)])
	case model.StatusManual:
		return "▶"
	case model.StatusPending, model.StatusWaitingForResource, model.StatusPreparing, model.StatusScheduled:
		return "◷"
	case model.StatusCanceled:
		return "⊘"
	default:
		return "○"
	}
}

// StatusColor returns the colour for a status.
func StatusColor(s model.Status) lipgloss.Color {
	switch s {
	case model.StatusSuccess:
		return ColorOK
	case model.StatusFailed:
		return ColorFail
	case model.StatusRunning:
		return ColorRunning
	case model.StatusManual:
		return ColorManual
	case model.StatusPending, model.StatusWaitingForResource, model.StatusPreparing, model.StatusScheduled:
		return ColorPending
	default:
		return ColorDim
	}
}

// StatusStyle returns the foreground style for a status.
func StatusStyle(s model.Status) lipgloss.Style {
	return lipgloss.NewStyle().Foreground(StatusColor(s))
}

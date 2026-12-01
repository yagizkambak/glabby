// Package modal provides confirmation dialogs styled with the shared TUI theme.
package modal

import (
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/ui/components/internal/frame"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
)

const maxModalWidth = 68

// Result is the outcome of handling a message in a Confirm dialog.
type Result int

// Modal outcomes.
const (
	None Result = iota
	Confirmed
	Canceled
)

// Confirm is a modal confirmation dialog.
type Confirm struct {
	Title        string
	Body         string
	Warning      string
	ConfirmLabel string
	CancelLabel  string
}

// NewConfirm returns a confirmation dialog with default button labels.
func NewConfirm(title, body string) *Confirm {
	return &Confirm{
		Title:        title,
		Body:         body,
		ConfirmLabel: "Confirm",
		CancelLabel:  "Cancel",
	}
}

// Update handles y/enter (Confirmed) and n/esc (Canceled); all other messages return None.
func (c *Confirm) Update(msg tea.Msg) Result {
	k, ok := msg.(tea.KeyMsg)
	if !ok {
		return None
	}
	switch k.String() {
	case "y", "Y", "enter":
		return Confirmed
	case "n", "N", "esc":
		return Canceled
	default:
		return None
	}
}

// CapturingInput implements ui.InputCapturer; a modal always captures keyboard input while open.
func (c *Confirm) CapturingInput() bool {
	return true
}

// View renders the confirmation dialog inside a rounded border fitting within width.
func (c *Confirm) View(width int) string {
	if c == nil || width <= 0 {
		return ""
	}
	boxW := min(width, maxModalWidth)
	if boxW < 4 {
		return ansi.Truncate(c.Title, boxW, "")
	}

	inner := boxW - 2
	padX := 1
	if inner < 4 {
		padX = 0
	}
	contentW := inner - 2*padX

	rows := c.textRows(contentW)
	if len(rows) > 0 {
		rows = append(rows, "")
	}
	actions := theme.Key.Render("[y/enter]") + " " + theme.OK.Render(orDefault(c.ConfirmLabel, "Confirm")) +
		"   " + theme.Key.Render("[n/esc]") + " " + theme.Dim.Render(orDefault(c.CancelLabel, "Cancel"))
	rows = append(rows, actions)

	return frame.Box(rows, boxW, padX)
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// textRows renders title, body and warning, separated by blank rows.
func (c *Confirm) textRows(contentW int) []string {
	var rows []string
	if c.Title != "" {
		for _, line := range frame.Wrap(c.Title, contentW) {
			rows = append(rows, theme.Key.Render(line))
		}
	}
	sep := func() {
		if len(rows) > 0 {
			rows = append(rows, "")
		}
	}
	if c.Body != "" {
		sep()
		rows = append(rows, frame.Wrap(c.Body, contentW)...)
	}
	if c.Warning != "" {
		sep()
		for _, line := range frame.Wrap("⚠ "+c.Warning, contentW) {
			rows = append(rows, theme.Warn.Render(line))
		}
	}
	return rows
}

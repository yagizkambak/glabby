package modal

import (
	tea "github.com/charmbracelet/bubbletea"
)

// Pending is a confirm dialog together with the action it guards. The zero
// value is idle. Views embed it by value and route keys to it first.
type Pending struct {
	confirm *Confirm
	action  func() tea.Cmd
}

// Ask opens c; action runs when the user confirms.
func (p *Pending) Ask(c *Confirm, action func() tea.Cmd) {
	p.confirm, p.action = c, action
}

// Active reports whether a dialog is open.
func (p *Pending) Active() bool { return p.confirm != nil }

// Key handles one key press: y/enter runs the action, n/esc drops it.
func (p *Pending) Key(m tea.KeyMsg) tea.Cmd {
	if p.confirm == nil {
		return nil
	}
	switch p.confirm.Update(m) {
	case Confirmed:
		fn := p.action
		p.confirm, p.action = nil, nil
		if fn != nil {
			return fn()
		}
	case Canceled:
		p.confirm, p.action = nil, nil
	}
	return nil
}

// View renders the dialog box for width w, or "" when idle. The caller centres
// it with ui.Overlay, which keeps this package free of internal/ui.
func (p *Pending) View(w int) string {
	if p.confirm == nil {
		return ""
	}
	return p.confirm.View(w)
}

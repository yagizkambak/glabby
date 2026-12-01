// Package viewtest drives one ui.View in a test: it runs the commands a
// message produces, feeds the answers back, and records toasts and
// notifications instead of delivering them. It lives apart from uitest
// because it imports internal/ui, which uitest must not.
package viewtest

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

// Driver feeds messages to View and records what it asked the shell for.
type Driver struct {
	View   ui.View
	Toasts []string
	// Actions holds the telemetry action of every toast, "" for plain ones.
	Actions []string
	Notes   []string
}

// Clip is a clipboard that records what was copied.
type Clip struct{ Got []string }

// Copy records text.
func (c *Clip) Copy(text string) error { c.Got = append(c.Got, text); return nil }

// Open runs Init and delivers what it produced.
func (d *Driver) Open() *Driver {
	d.Deliver(uitest.Msgs(d.View.Init())...)
	return d
}

// Deliver feeds msgs to the view and, recursively, whatever its commands
// produce. Toasts and notifications are recorded, not delivered.
func (d *Driver) Deliver(msgs ...tea.Msg) {
	for _, m := range msgs {
		switch m := m.(type) {
		case ui.ToastMsg:
			d.Toasts, d.Actions = append(d.Toasts, m.Text), append(d.Actions, m.Action)
			continue
		case ui.NotifyMsg:
			d.Notes = append(d.Notes, m.Text)
			continue
		}
		d.Deliver(d.Step(m)...)
	}
}

// Step feeds msgs to the view and returns what its commands produced,
// undelivered.
func (d *Driver) Step(msgs ...tea.Msg) []tea.Msg {
	var out []tea.Msg
	for _, m := range msgs {
		v, cmd := d.View.Update(m)
		d.View = v
		out = append(out, uitest.Msgs(cmd)...)
	}
	return out
}

// Hold presses k and returns what it started, undelivered: the test decides
// when, and in what order, the answers arrive.
func (d *Driver) Hold(k string) []tea.Msg { return d.Step(uitest.Key(k)) }

// Press presses each key and delivers what it started.
func (d *Driver) Press(keys ...string) {
	for _, k := range keys {
		d.Deliver(d.Hold(k)...)
	}
}

// Type presses one key per rune of s.
func (d *Driver) Type(s string) {
	for _, r := range s {
		d.Press(string(r))
	}
}

// Screen is the view at w×h without colour.
func (d *Driver) Screen(w, h int) string { return uitest.Strip(d.View.View(w, h)) }

// LastToast is the latest recorded toast, "" when there is none.
func (d *Driver) LastToast() string { return last(d.Toasts) }

// LastAction is the telemetry action of the latest toast, "" when it has none.
func (d *Driver) LastAction() string { return last(d.Actions) }

// ToastActions lists the telemetry action of every ToastMsg in msgs.
func ToastActions(msgs []tea.Msg) []string {
	var out []string
	for _, m := range msgs {
		if t, ok := m.(ui.ToastMsg); ok {
			out = append(out, t.Action)
		}
	}
	return out
}

// LastNote is the latest recorded notification, "" when there is none.
func (d *Driver) LastNote() string { return last(d.Notes) }

func last(s []string) string {
	if len(s) == 0 {
		return ""
	}
	return s[len(s)-1]
}

// AssertPasteSafe opens an input with the open keys, pastes
// uitest.HostilePaste into it, and fails if the frame (while typing, and after
// enter applies it) still holds anything Dirty. The plain letters of the
// paste must survive, so a view that drops the whole paste fails too.
func (d *Driver) AssertPasteSafe(t *testing.T, w, h int, open ...string) {
	t.Helper()
	d.Press(open...)
	d.Deliver(uitest.Paste(uitest.HostilePaste))
	check := func(stage string) {
		t.Helper()
		out := d.View.View(w, h)
		if uitest.Dirty(out) {
			t.Fatalf("%s: frame carries a control sequence:\n%q", stage, out)
		}
		if s := uitest.Strip(out); !strings.Contains(s, "abc") {
			t.Fatalf("%s: pasted text missing from the frame:\n%s", stage, s)
		}
	}
	check("typing")
	d.Press("enter")
	check("applied")
}

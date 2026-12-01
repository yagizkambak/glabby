package viewtest_test

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"gitlab.com/yagizkambak/glabby/internal/poller"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest/viewtest"
)

type pinged struct{ n int }

// echo is a view that asks for a toast per key, a notification on "n", and
// one follow-up message on "p".
type echo struct {
	keys  []string
	pings int
}

func (e *echo) Init() tea.Cmd               { return func() tea.Msg { return pinged{} } }
func (e *echo) Title() string               { return "echo" }
func (e *echo) Subscriptions() []poller.Job { return nil }
func (e *echo) Hints() []ui.Hint            { return nil }
func (e *echo) View(_, _ int) string        { return "\x1b[1mscreen\x1b[0m" }
func (e *echo) Update(msg tea.Msg) (ui.View, tea.Cmd) {
	switch m := msg.(type) {
	case pinged:
		e.pings++
	case tea.KeyMsg:
		e.keys = append(e.keys, m.String())
		switch m.String() {
		case "n":
			return e, func() tea.Msg { return ui.NotifyMsg{Text: "note"} }
		case "p":
			return e, func() tea.Msg { return pinged{} }
		}
		return e, ui.Toast("key " + m.String())
	}
	return e, nil
}

func TestDriver(t *testing.T) {
	e := &echo{}
	d := (&viewtest.Driver{View: e}).Open()
	if e.pings != 1 {
		t.Fatalf("Open must deliver Init's message: %d", e.pings)
	}
	d.Type("ab")
	if d.LastToast() != "key b" || len(d.Toasts) != 2 || len(e.keys) != 2 {
		t.Errorf("toasts %v keys %v", d.Toasts, e.keys)
	}
	d.Press("n")
	if d.LastNote() != "note" {
		t.Errorf("notes %v", d.Notes)
	}
	if held := d.Hold("p"); len(held) != 1 || e.pings != 1 {
		t.Errorf("Hold must not deliver: held %d pings %d", len(held), e.pings)
	}
	d.Press("p")
	if e.pings != 2 {
		t.Errorf("Press must deliver the follow-up: %d", e.pings)
	}
	if got := d.Screen(10, 2); got != "screen" {
		t.Errorf("screen = %q", got)
	}
}

func TestClip(t *testing.T) {
	var c viewtest.Clip
	if err := c.Copy("x"); err != nil || len(c.Got) != 1 || c.Got[0] != "x" {
		t.Errorf("got %v err %v", c.Got, err)
	}
}

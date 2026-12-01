package modal_test

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"gitlab.com/yagizkambak/glabby/internal/ui/components/modal"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

type ranMsg struct{}

func TestPendingConfirmRunsAction(t *testing.T) {
	var p modal.Pending
	if p.Active() || p.Key(uitest.Key("y")) != nil {
		t.Fatal("idle Pending must ignore keys")
	}
	p.Ask(modal.NewConfirm("T", "B"), func() tea.Cmd { return func() tea.Msg { return ranMsg{} } })
	if !p.Active() {
		t.Fatal("not active after Ask")
	}
	if p.Key(uitest.Key("x")) != nil || !p.Active() {
		t.Fatal("other keys leave the dialog open")
	}
	cmd := p.Key(uitest.Key("y"))
	if p.Active() || cmd == nil {
		t.Fatal("y must close the dialog and return the action's command")
	}
	if _, ok := cmd().(ranMsg); !ok {
		t.Fatal("wrong command")
	}
}

func TestPendingCancelAndEnter(t *testing.T) {
	for _, tc := range []struct {
		key string
		run bool
	}{{"n", false}, {"esc", false}, {"enter", true}} {
		var p modal.Pending
		ran := false
		p.Ask(modal.NewConfirm("T", "B"), func() tea.Cmd { ran = true; return nil })
		p.Key(uitest.Key(tc.key))
		if p.Active() || ran != tc.run {
			t.Errorf("%s: active=%v ran=%v", tc.key, p.Active(), ran)
		}
	}
}

func TestPendingView(t *testing.T) {
	var p modal.Pending
	if p.View(20) != "" {
		t.Fatal("idle view must be empty")
	}
	p.Ask(modal.NewConfirm("Title", "Body"), nil)
	if out := p.View(20); !strings.Contains(uitest.Strip(out), "Title") {
		t.Fatal("view missing dialog")
	}
	if p.Key(uitest.Key("y")) != nil {
		t.Fatal("nil action yields nil command")
	}
}

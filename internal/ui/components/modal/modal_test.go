package modal_test

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/poller"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/modal"
)

func keyRune(r rune) tea.KeyMsg {
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}}
}

func TestModalConfirmAndCancel(t *testing.T) {
	cases := []struct {
		name string
		msg  tea.Msg
		want modal.Result
	}{
		{name: "y confirms", msg: keyRune('y'), want: modal.Confirmed},
		{name: "Y confirms", msg: keyRune('Y'), want: modal.Confirmed},
		{name: "enter confirms", msg: tea.KeyMsg{Type: tea.KeyEnter}, want: modal.Confirmed},
		{name: "n cancels", msg: keyRune('n'), want: modal.Canceled},
		{name: "N cancels", msg: keyRune('N'), want: modal.Canceled},
		{name: "esc cancels", msg: tea.KeyMsg{Type: tea.KeyEsc}, want: modal.Canceled},
		{name: "other key ignored", msg: keyRune('x'), want: modal.None},
		{name: "colon ignored", msg: keyRune(':'), want: modal.None},
		{name: "non-key ignored", msg: ui.TickMsg{Frame: 1}, want: modal.None},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := modal.NewConfirm("Retry pipeline #42?", "This creates a new pipeline run.")
			if got := c.Update(tc.msg); got != tc.want {
				t.Fatalf("Update(%v) = %v, want %v", tc.msg, got, tc.want)
			}
		})
	}
}

func TestModalRendersWarning(t *testing.T) {
	c := modal.NewConfirm("Deploy to production?", "Runs deploy:prod manual job.")
	c.Warning = "Production database migrations will execute."
	c.ConfirmLabel = "Deploy"
	c.CancelLabel = "Abort"

	out := c.View(64)
	plain := ansi.Strip(out)
	for _, want := range []string{
		"Deploy to production?",
		"Runs deploy:prod manual job.",
		"Production database migrations will execute.",
		"Deploy",
		"Abort",
	} {
		if !strings.Contains(plain, want) {
			t.Errorf("View(64) missing %q:\n%s", want, plain)
		}
	}

	// Narrow and zero widths must never panic and never exceed width.
	for _, w := range []int{0, 1, 4, 12, 30, 64, 120} {
		rendered := c.View(w)
		if w == 0 {
			if rendered != "" {
				t.Errorf("View(0) = %q, want empty", rendered)
			}
			continue
		}
		for i, line := range strings.Split(rendered, "\n") {
			if lw := ansi.StringWidth(line); lw > w {
				t.Errorf("width=%d line %d exceeds width: got %d (%q)", w, i, lw, ansi.Strip(line))
			}
		}
	}
}

type modalHostView struct {
	confirm *modal.Confirm
	leaked  []string
	lastRes modal.Result
}

func (v *modalHostView) Init() tea.Cmd               { return nil }
func (v *modalHostView) Title() string               { return "host" }
func (v *modalHostView) Hints() []ui.Hint            { return nil }
func (v *modalHostView) Subscriptions() []poller.Job { return nil }
func (v *modalHostView) View(width, _ int) string {
	if v.confirm == nil {
		return ""
	}
	return v.confirm.View(width)
}

func (v *modalHostView) CapturingInput() bool { return v.confirm != nil && v.confirm.CapturingInput() }

func (v *modalHostView) Update(msg tea.Msg) (ui.View, tea.Cmd) {
	if v.confirm != nil {
		if res := v.confirm.Update(msg); res != modal.None {
			v.lastRes = res
			v.confirm = nil
		}
		return v, nil
	}
	if k, ok := msg.(tea.KeyMsg); ok {
		v.leaked = append(v.leaked, k.String())
	}
	return v, nil
}

func TestModalCapturesInput(t *testing.T) {
	var _ ui.InputCapturer = (*modal.Confirm)(nil)

	c := modal.NewConfirm("Cancel job?", "Stops the running job.")
	if !c.CapturingInput() {
		t.Fatal("CapturingInput() = false, want true")
	}

	host := &modalHostView{confirm: c}
	root := &modalHostView{} // underlying view on stack
	mods := []ui.Module{{
		Name: "root",
		New:  func(ui.Deps) ui.View { return root },
	}}
	sh := ui.NewShell(ui.Deps{}, mods, "root", nil, ui.WithBell(nil))
	sh.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	sh.Update(ui.PushMsg{View: host})

	// While modal is open, ':', 'j', 'k', 'q' must not open palette or leak to underlying view.
	for _, r := range []rune{':', 'j', 'k', 'q'} {
		_, cmd := sh.Update(keyRune(r))
		if cmd != nil {
			t.Fatalf("key %q returned unexpected cmd while modal open", string(r))
		}
	}
	if strings.Contains(ansi.Strip(sh.View()), " :█") {
		t.Fatal("palette opened while modal was capturing input")
	}
	if len(host.leaked) != 0 || len(root.leaked) != 0 {
		t.Fatalf("keys leaked while modal open: host=%v root=%v", host.leaked, root.leaked)
	}

	// ctrl+c must still quit the shell even while modal captures input.
	_, quitCmd := sh.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if quitCmd == nil {
		t.Fatal("ctrl+c did not return quit command while modal open")
	}
	if _, ok := quitCmd().(tea.QuitMsg); !ok {
		t.Fatalf("ctrl+c command did not produce tea.QuitMsg")
	}

	// esc cancels the modal instead of popping the stack in the shell.
	sh.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if host.lastRes != modal.Canceled {
		t.Fatalf("esc result = %v, want Canceled", host.lastRes)
	}
	if host.confirm != nil {
		t.Fatal("modal should be closed after esc")
	}
	// Stack should still have host on top (esc was consumed by modal, not shell).
	if !strings.Contains(ansi.Strip(sh.View()), "host") {
		t.Fatalf("esc popped view stack instead of canceling modal:\n%s", ansi.Strip(sh.View()))
	}
}

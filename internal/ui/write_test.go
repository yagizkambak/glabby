package ui

import (
	"context"
	"errors"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

type afterMsg struct{}

func TestWriteCmdSuccessAndError(t *testing.T) {
	raw := WriteCmd("done", func(context.Context) error { return nil }, afterMsg{})()
	if _, isBatch := raw.(tea.BatchMsg); isBatch {
		t.Fatalf("success = %#v, want a sequence (not a batch) so after runs before refresh", raw)
	}
	ok := uitest.Msgs(func() tea.Msg { return raw })
	want := []tea.Msg{afterMsg{}, ToastMsg{Text: "done"}, RefreshMsg{}}
	if len(ok) != len(want) {
		t.Fatalf("success msgs = %#v, want %#v", ok, want)
	}
	for i := range want {
		if ok[i] != want[i] {
			t.Fatalf("success msg %d = %#v, want %#v", i, ok[i], want[i])
		}
	}

	bad := uitest.Msgs(WriteCmd("done", func(context.Context) error { return errors.New("boom\n  bad") }, afterMsg{}))
	if len(bad) != 1 || bad[0] != (ToastMsg{Text: "boom bad"}) {
		t.Fatalf("error msgs = %#v, want one error toast", bad)
	}

	var deadline bool
	WriteCmd("x", func(ctx context.Context) error {
		_, deadline = ctx.Deadline()
		return nil
	})()
	if !deadline {
		t.Fatal("call context has no timeout")
	}
}

func TestPollIntervalMin(t *testing.T) {
	if got := PollInterval(config.Context{}, 10*time.Second); got != 10*time.Second {
		t.Fatalf("default poll with floor = %v, want 10s", got)
	}
	if got := PollInterval(config.Context{PollInterval: time.Minute}, 10*time.Second); got != time.Minute {
		t.Fatalf("long poll = %v, want 1m", got)
	}
}

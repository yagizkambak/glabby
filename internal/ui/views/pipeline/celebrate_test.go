package pipeline

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/state"
	"gitlab.com/yagizkambak/glabby/internal/ui"
)

func TestGraphFinishCelebratesInDecember(t *testing.T) {
	dec := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	d := newDeps()
	d.Experiments = map[string]bool{"celebrate": true}
	d.Celebrated = state.NewCelebrated(filepath.Join(t.TempDir(), "celebrated.json"))
	v := New(d, "g/p", 42).(*View)
	v.now = func() time.Time { return dec }
	sendGraph(v, graphWith(model.StatusRunning))
	m, ok := sendGraph(v, graphWith(model.StatusSuccess)).(ui.CelebrateMsg)
	if !ok || m.Kind != ui.CelebrateDecember || m.Toast != "✓ pipeline #42 passed · merry christmas" {
		t.Fatalf("got %#v", m)
	}
	// The next pipeline the same day gets the normal toast.
	w := New(d, "g/p", 43).(*View)
	w.now = v.now
	sendGraph(w, graphWith(model.StatusRunning))
	if n, ok := sendGraph(w, graphWith(model.StatusSuccess)).(ui.NotifyMsg); !ok || n.Text != "✓ pipeline #43 passed" {
		t.Fatalf("second pipeline: %#v", n)
	}
	// With the experiment off even a December pass keeps the normal toast.
	off := newDeps()
	off.Celebrated = d.Celebrated
	x := New(off, "g/p", 44).(*View)
	x.now = func() time.Time { return dec.AddDate(0, 0, 1) }
	sendGraph(x, graphWith(model.StatusRunning))
	if n, ok := sendGraph(x, graphWith(model.StatusSuccess)).(ui.NotifyMsg); !ok || n.Text != "✓ pipeline #44 passed" {
		t.Fatalf("experiment off: %#v", n)
	}
}

func TestGraphFinishTouchesNoFileInUpdate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "celebrated.json")
	d := newDeps()
	d.Experiments = map[string]bool{"celebrate": true}
	d.Celebrated = state.NewCelebrated(path)
	v := New(d, "g/p", 42).(*View)
	v.now = func() time.Time { return time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC) }
	sendGraph(v, graphWith(model.StatusRunning))
	_, cmd := v.Update(LoadedMsg{Key: v.key(), Graph: graphWith(model.StatusSuccess)})
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("Update touched the state file: %v", err)
	}
	if _, ok := cmd().(ui.CelebrateMsg); !ok {
		t.Fatal("no celebration from the command")
	}
}

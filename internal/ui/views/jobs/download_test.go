package jobs

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"gitlab.com/yagizkambak/glabby/internal/gitlab"

	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/download"
	"gitlab.com/yagizkambak/glabby/internal/download/downloadtest"
	"gitlab.com/yagizkambak/glabby/internal/gitlab/gitlabtest"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

type dlEnv struct {
	fake *gitlabtest.Fake
	mgr  *download.Manager
	v    *View
}

// newDLEnv loads the fixtures into a view whose deps carry a download manager.
func newDLEnv(t *testing.T, write bool) dlEnv {
	t.Helper()
	fake := &gitlabtest.Fake{ListJobArtifactsFn: func(context.Context, string, int) ([]model.Artifact, error) {
		return []model.Artifact{{Name: "artifacts.zip", Type: "archive", Size: 10}, {Name: "report.xml.gz", Type: "junit", Size: 5}}, nil
	}}
	mgr := download.New(t.TempDir(), false, 1<<30)
	t.Cleanup(mgr.Close)
	d := ui.Deps{Client: fake, Context: config.Context{Name: "t", Host: "gitlab.com"}, Project: "g/p", CanWrite: write, Downloads: mgr}
	return dlEnv{fake: fake, mgr: mgr, v: loaded(newView(d, func() time.Time { return fixedNow }), fixtures())}
}

// send gives a key to the view and every message its command yields.
func (e *dlEnv) send(k string) {
	nv, cmd := e.v.Update(uitest.Key(k))
	e.v = nv.(*View)
	for _, m := range uitest.Msgs(cmd) {
		nv, _ = e.v.Update(m)
		e.v = nv.(*View)
	}
}

func (e *dlEnv) listCalls() int {
	n := 0
	for _, c := range e.fake.CallNames() {
		if c == "ListJobArtifacts" {
			n++
		}
	}
	return n
}

func hasHint(hs []ui.Hint, key, label string) bool {
	for _, h := range hs {
		if h.Key == key && h.Label == label && !h.Disabled {
			return true
		}
	}
	return false
}

func TestDOpensArtifactDialog(t *testing.T) {
	e := newDLEnv(t, true)
	e.send("d")
	if !e.v.CapturingInput() || e.listCalls() != 1 {
		t.Fatalf("capturing=%v list calls=%d", e.v.CapturingInput(), e.listCalls())
	}
	out := uitest.Strip(e.v.View(118, 23))
	if !strings.Contains(out, "Download artifact") || !strings.Contains(out, "lint #") {
		t.Fatalf("dialog not drawn:\n%s", out)
	}
	if h := e.v.Hints(); h[0].Key != "enter" || h[0].Label != "download" {
		t.Fatalf("hints %v", h)
	}
	e.send("j")
	if out := uitest.Strip(e.v.View(118, 23)); !strings.Contains(out, "▌ report.xml.gz") || e.v.cur.Sel != 0 {
		t.Fatalf("j did not reach the dialog (sel %d):\n%s", e.v.cur.Sel, out)
	}
	if nv, _ := e.v.Update(ui.TickMsg{Frame: 3}); nv.(*View).frame != 3 {
		t.Fatal("tick did not reach the view")
	}
	e.send("esc")
	if e.v.CapturingInput() {
		t.Fatal("esc must close the dialog")
	}
}

func TestDDuringDownloadAsksCancel(t *testing.T) {
	e := newDLEnv(t, true)
	downloadtest.Block(t, e.mgr)
	if h := e.v.Hints(); !hasHint(h, "d", "cancel download") {
		t.Fatalf("hints %v", h)
	}
	e.send("d")
	if out := uitest.Strip(e.v.View(118, 23)); !strings.Contains(out, "Cancel download?") || e.listCalls() != 0 {
		t.Fatalf("no cancel question (list calls %d):\n%s", e.listCalls(), out)
	}
	if h := e.v.Hints(); h[0].Label != "cancel download" || h[1].Label != "keep" {
		t.Fatalf("hints %v", h)
	}
}

func TestDReadOnlyAllowed(t *testing.T) {
	e := newDLEnv(t, false)
	if !hasHint(e.v.Hints(), "d", "download") {
		t.Fatalf("hint missing or disabled: %v", e.v.Hints())
	}
	e.send("d")
	if !e.v.CapturingInput() || e.listCalls() != 1 {
		t.Fatalf("read-only token must open the dialog (list calls %d)", e.listCalls())
	}
}

func TestDIgnoredWhileCapturing(t *testing.T) {
	e := newDLEnv(t, true)
	e.send("/")
	e.send("d")
	if e.listCalls() != 0 || !e.v.search.Active() {
		t.Fatalf("d opened the dialog while searching (list calls %d, search active %v)", e.listCalls(), e.v.search.Active())
	}
	e = newDLEnv(t, true)
	e.v.items[0].Retryable = true
	e.send("r")
	if !e.v.pending.Active() {
		t.Fatal("retry modal not open")
	}
	e.send("d")
	if !e.v.pending.Active() || e.listCalls() != 0 {
		t.Fatalf("d reached the view under a modal (list calls %d)", e.listCalls())
	}
}

func TestDWithoutSelectionDoesNothing(t *testing.T) {
	e := newDLEnv(t, true)
	e.send("2") // running tab has one job; empty after clearing items
	e.v.items = nil
	e.send("d")
	if e.v.CapturingInput() || e.listCalls() != 0 {
		t.Fatal("d without a selected row must do nothing")
	}
}

// assertFrameFits fails when a frame is taller or wider than the terminal.
func assertFrameFits(t *testing.T, out string, w, h int) {
	t.Helper()
	lines := strings.Split(out, "\n")
	if len(lines) > h {
		t.Errorf("%dx%d: %d lines", w, h, len(lines))
	}
	for _, l := range lines {
		if lipgloss.Width(l) > w {
			t.Errorf("%dx%d: line of width %d: %q", w, h, lipgloss.Width(l), l)
			return
		}
	}
}

func TestDialogFitsSmallTerminals(t *testing.T) {
	e := newDLEnv(t, true)
	e.send("d")
	if !e.v.CapturingInput() {
		t.Fatal("dialog not open")
	}
	for _, w := range []int{1, 2, 40, 80, 118} {
		for _, h := range []int{3, 24} {
			assertFrameFits(t, e.v.View(w, h), w, h)
		}
	}
}

func TestDListErrorShowsInDialog(t *testing.T) {
	for _, code := range []int{403, 404} {
		e := newDLEnv(t, true)
		e.fake.ListJobArtifactsFn = func(context.Context, string, int) ([]model.Artifact, error) {
			return nil, &gitlab.HTTPError{StatusCode: code, Op: "list artifacts"}
		}
		e.send("d")
		out := uitest.Strip(e.v.View(104, 24))
		if !e.v.CapturingInput() || !strings.Contains(out, "Download artifact") || strings.Contains(out, "artifacts.zip") {
			t.Fatalf("%d: dialog should show the error, not rows:\n%s", code, out)
		}
		e.send("esc")
		if e.v.CapturingInput() {
			t.Fatalf("%d: esc must close the dialog", code)
		}
	}
}

func TestDEmptyListToastsAndStaysClosed(t *testing.T) {
	e := newDLEnv(t, true)
	e.fake.ListJobArtifactsFn = func(context.Context, string, int) ([]model.Artifact, error) { return nil, nil }
	_, cmd := e.v.Update(uitest.Key("d"))
	var toast bool
	for _, m := range uitest.Msgs(cmd) {
		if m == tea.Msg(ui.ToastMsg{Text: "no artifacts"}) {
			toast = true
		}
		nv, _ := e.v.Update(m)
		e.v = nv.(*View)
	}
	if !toast || e.v.CapturingInput() {
		t.Fatalf("toast=%v capturing=%v", toast, e.v.CapturingInput())
	}
}

func TestDOnBridgeRowToasts(t *testing.T) {
	e := newDLEnv(t, true)
	e.v.items[0].Bridge = true
	_, cmd := e.v.Update(uitest.Key("d"))
	if got := uitest.Msgs(cmd); len(got) != 1 || got[0] != tea.Msg(ui.ToastMsg{Text: "bridge jobs have no artifacts"}) || e.listCalls() != 0 {
		t.Fatalf("bridge: %v (list calls %d)", got, e.listCalls())
	}
}

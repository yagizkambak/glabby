package joblog

import (
	"context"
	"strings"
	"testing"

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

// newDLEnv builds a log view whose deps carry a download manager.
func newDLEnv(t *testing.T, write bool, st model.JobState) dlEnv {
	t.Helper()
	fake := &gitlabtest.Fake{ListJobArtifactsFn: func(context.Context, string, int) ([]model.Artifact, error) {
		return []model.Artifact{{Name: "artifacts.zip", Type: "archive", Size: 10}, {Name: "report.xml.gz", Type: "junit", Size: 5}}, nil
	}}
	mgr := download.New(t.TempDir(), false, 1<<30)
	t.Cleanup(mgr.Close)
	d := ui.Deps{Client: fake, Context: config.Context{Name: "t", Host: "gitlab.com"}, Project: "g/p", CanWrite: write, Downloads: mgr}
	v := New(d, "g/p", 104, "unit").(*View)
	nv, _ := v.Update(ui.ResizeMsg{Width: 104, Height: 24})
	return dlEnv{fake: fake, mgr: mgr, v: feed(nv.(*View), st, "line one\nline two\n")}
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
	e := newDLEnv(t, true, fixedState)
	e.send("d")
	if !e.v.CapturingInput() || e.listCalls() != 1 {
		t.Fatalf("capturing=%v list calls=%d", e.v.CapturingInput(), e.listCalls())
	}
	out := uitest.Strip(e.v.View(104, 24))
	if !strings.Contains(out, "Download artifact") || !strings.Contains(out, "unit #104") {
		t.Fatalf("dialog not drawn:\n%s", out)
	}
	if h := e.v.Hints(); h[0].Key != "enter" || h[0].Label != "download" {
		t.Fatalf("hints %v", h)
	}
	cursor := e.v.cursor
	e.send("j")
	if out := uitest.Strip(e.v.View(104, 24)); !strings.Contains(out, "▌ report.xml.gz") || e.v.cursor != cursor {
		t.Fatalf("j did not reach the dialog:\n%s", out)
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
	e := newDLEnv(t, true, fixedState)
	downloadtest.Block(t, e.mgr)
	if h := e.v.Hints(); !hasHint(h, "d", "cancel download") {
		t.Fatalf("hints %v", h)
	}
	e.send("d")
	if out := uitest.Strip(e.v.View(104, 24)); !strings.Contains(out, "Cancel download?") || e.listCalls() != 0 {
		t.Fatalf("no cancel question (list calls %d):\n%s", e.listCalls(), out)
	}
	if h := e.v.Hints(); h[0].Label != "cancel download" || h[1].Label != "keep" {
		t.Fatalf("hints %v", h)
	}
}

func TestDReadOnlyAllowed(t *testing.T) {
	e := newDLEnv(t, false, fixedState)
	if !hasHint(e.v.Hints(), "d", "download") {
		t.Fatalf("hint missing or disabled: %v", e.v.Hints())
	}
	e.send("d")
	if !e.v.CapturingInput() || e.listCalls() != 1 {
		t.Fatalf("read-only token must open the dialog (list calls %d)", e.listCalls())
	}
}

func TestDIgnoredWhileCapturing(t *testing.T) {
	e := newDLEnv(t, true, fixedState)
	e.send("/")
	e.send("d")
	if e.listCalls() != 0 || e.v.input != "d" {
		t.Fatalf("d opened the dialog while searching (list calls %d, input %q)", e.listCalls(), e.v.input)
	}
	e = newDLEnv(t, true, fixedState)
	e.send("v")
	if !e.v.selecting {
		t.Fatal("selection not active")
	}
	e.send("d")
	if e.listCalls() != 0 || !e.v.selecting {
		t.Fatalf("d opened the dialog while selecting (list calls %d)", e.listCalls())
	}
}

func TestDHalfPageStaysOnCtrlD(t *testing.T) {
	e := newDLEnv(t, true, fixedState)
	e.send("ctrl+d")
	if e.listCalls() != 0 {
		t.Fatal("ctrl+d must stay half-page")
	}
}

func TestDOnTerminalAndTruncatedLog(t *testing.T) {
	done := fixedState
	done.Status = model.StatusSuccess
	e := newDLEnv(t, true, done)
	e.v.truncated = true
	e.send("d")
	if !e.v.CapturingInput() || e.listCalls() != 1 {
		t.Fatalf("truncated log must not stop the dialog (list calls %d)", e.listCalls())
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
	e := newDLEnv(t, true, fixedState)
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
		e := newDLEnv(t, true, fixedState)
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
	e := newDLEnv(t, true, fixedState)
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

// The environments view opens the log with a title instead of the job name.
func TestDUsesTheJobNameNotTheTitle(t *testing.T) {
	e := newDLEnv(t, true, model.JobState{ID: 104, Name: "deploy", Status: model.StatusSuccess})
	e.v.name = "production #42"
	e.send("d")
	if out := uitest.Strip(e.v.View(104, 24)); !strings.Contains(out, "deploy #104") {
		t.Fatalf("dialog does not name the job:\n%s", out)
	}
	e = newDLEnv(t, true, model.JobState{})
	e.send("d")
	if out := uitest.Strip(e.v.View(104, 24)); !strings.Contains(out, "unit #104") {
		t.Fatalf("no fallback before the first trace:\n%s", out)
	}
}

// r, y, then d before the retry answers: the new log must not bury an open dialog.
func TestRetryAnswerClosesTheDialogItBuries(t *testing.T) {
	a := newActionFake()
	a.ListJobArtifactsFn = func(context.Context, string, int) ([]model.Artifact, error) {
		return []model.Artifact{{Name: "a.zip", Type: "archive", Size: 1}}, nil
	}
	mgr := download.New(t.TempDir(), false, 1<<30)
	t.Cleanup(mgr.Close)
	d := newDeps(a.Fake)
	d.CanWrite, d.Downloads = true, mgr
	v := press(feed(New(d, "g/p", 104, "unit").(*View), fixedState, "line 1\n"), "r")
	nv, cmd := v.Update(uitest.Key("y"))
	v = nv.(*View)
	retried := uitest.Msgs(cmd) // the answer is still on its way
	nv, cmd = v.Update(uitest.Key("d"))
	v = nv.(*View)
	for _, m := range uitest.Msgs(cmd) {
		nv, _ = v.Update(m)
		v = nv.(*View)
	}
	if !v.CapturingInput() {
		t.Fatal("d must open the dialog while the retry runs")
	}
	for _, m := range retried {
		nv, _ = v.Update(m)
		v = nv.(*View)
	}
	if v.CapturingInput() {
		t.Fatal("the dialog stayed open under the pushed log")
	}
}

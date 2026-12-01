package joblog

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/gitlab"
	"gitlab.com/yagizkambak/glabby/internal/gitlab/gitlabtest"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/poller"
	"gitlab.com/yagizkambak/glabby/internal/telemetry"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest/viewtest"
)

const sectionLog = "Running with gitlab-runner 17.0\n" +
	"\x1b[0Ksection_start:1000:prepare_executor[collapsed=true]\r\x1b[0K\x1b[36;1mPreparing the \"docker\" executor\x1b[0;m\n" +
	"Using Docker executor\n" +
	"\x1b[0Ksection_end:1005:prepare_executor\r\x1b[0K\n" +
	"\x1b[0Ksection_start:1005:step_script\r\x1b[0K\x1b[32;1m$ make test\x1b[0;m\n" +
	"ok  \tpkg\t0.1s\n" +
	"PASS pkg two\n" +
	"\x1b[0Ksection_end:1030:step_script\r\x1b[0K\n" +
	"PASS Job succeeded\n"

func newDeps(f *gitlabtest.Fake) ui.Deps {
	return ui.Deps{Client: f, Context: config.Context{Name: "t", Host: "gitlab.com"}, Project: "g/p"}
}

func newView() *View {
	v := New(newDeps(&gitlabtest.Fake{}), "g/p", 104, "unit").(*View)
	nv, _ := v.Update(ui.ResizeMsg{Width: 104, Height: 12})
	return nv.(*View)
}

var fixedState = model.JobState{ID: 104, Name: "unit", Stage: "test", Status: model.StatusRunning, Duration: 83 * time.Second, Runner: "runner-1", PipelineIID: 42}

func feed(v *View, st model.JobState, chunks ...string) *View {
	for _, c := range chunks {
		nv, _ := v.Update(TraceMsg{Key: v.key(), Chunk: []byte(c), State: st})
		v = nv.(*View)
	}
	return v
}

func press(v *View, keys ...string) *View {
	for _, k := range keys {
		nv, _ := v.Update(uitest.Key(k))
		v = nv.(*View)
	}
	return v
}

func texts(v *View) []string {
	var out []string
	for _, l := range v.doc.Lines() {
		out = append(out, uitest.Strip(l.Text))
	}
	return out
}

func lineAt(v *View, row int) string {
	ls := v.doc.Lines()
	return uitest.Strip(ls[v.lineAt(row)].Text)
}

func manyLines(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	return b.String()
}

func TestLogAppendsChunks(t *testing.T) {
	v := feed(newView(), fixedState, "alpha\nbe", "ta\ngamma\n")
	got := strings.Join(texts(v), "|")
	if got != "alpha|beta|gamma" {
		t.Fatalf("lines = %q", got)
	}
	// Messages for other keys are dropped.
	nv, _ := v.Update(TraceMsg{Key: "trace:other:1", Chunk: []byte("zzz\n")})
	if got := strings.Join(texts(nv.(*View)), "|"); got != "alpha|beta|gamma" {
		t.Fatalf("foreign chunk applied: %q", got)
	}
	if v.Title() != "unit › log" {
		t.Fatalf("title = %q", v.Title())
	}
}

func TestLogFollowAndUnfollow(t *testing.T) {
	v := feed(newView(), fixedState, manyLines(100))
	if !v.follow || v.cursor != v.rows()-1 {
		t.Fatalf("follow=%v cursor=%d rows=%d, want following at bottom", v.follow, v.cursor, v.rows())
	}
	v = feed(v, fixedState, "more\n")
	if v.cursor != v.rows()-1 || lineAt(v, v.cursor) != "more" {
		t.Fatalf("follow did not track new line: cursor=%d rows=%d", v.cursor, v.rows())
	}
	v = press(v, "k")
	if v.follow {
		t.Fatal("k must disable follow")
	}
	at := v.cursor
	v = feed(v, fixedState, "later\n")
	if v.cursor != at {
		t.Fatalf("cursor moved while not following: %d -> %d", at, v.cursor)
	}
	v = press(v, "f")
	if !v.follow || v.cursor != v.rows()-1 {
		t.Fatalf("f should follow and jump to bottom: follow=%v cursor=%d", v.follow, v.cursor)
	}
	v = press(v, "g")
	if v.follow || v.cursor != 0 {
		t.Fatalf("g: follow=%v cursor=%d", v.follow, v.cursor)
	}
	v = press(v, "G")
	if !v.follow || v.cursor != v.rows()-1 {
		t.Fatalf("G: follow=%v cursor=%d", v.follow, v.cursor)
	}
	v = press(v, "ctrl+u")
	if v.follow || v.cursor >= v.rows()-1 {
		t.Fatalf("ctrl+u: follow=%v cursor=%d", v.follow, v.cursor)
	}
	before := v.cursor
	v = press(v, "ctrl+d")
	if v.cursor <= before {
		t.Fatalf("ctrl+d did not move down: %d -> %d", before, v.cursor)
	}
}

func TestLogFoldSection(t *testing.T) {
	v := feed(newView(), fixedState, sectionLog)
	// prepare_executor is collapsed by default: its body line is hidden.
	if got := v.rows(); got != 6 {
		t.Fatalf("rows = %d, want 6 (one body line hidden by collapsed=true)", got)
	}
	v = press(v, "g", "j") // header of prepare_executor
	v = press(v, " ")
	if got := v.rows(); got != 7 {
		t.Fatalf("rows after expand = %d, want 7", got)
	}
	v = press(v, "j", "j") // body line "Using Docker executor" then next; go back to body
	v = press(v, "k")
	if lineAt(v, v.cursor) != "Using Docker executor" {
		t.Fatalf("cursor on %q", lineAt(v, v.cursor))
	}
	v = press(v, " ") // space inside a section folds it and lands on the header
	if got := v.rows(); got != 6 {
		t.Fatalf("rows after fold from body = %d, want 6", got)
	}
	if !strings.Contains(lineAt(v, v.cursor), "Preparing") {
		t.Fatalf("cursor should land on header, got %q", lineAt(v, v.cursor))
	}
	out := uitest.Strip(v.View(104, 12))
	if !strings.Contains(out, "▸ Preparing") || !strings.Contains(out, "▾ $ make test") {
		t.Fatalf("markers missing:\n%s", out)
	}
}

func TestLogFoldFinished(t *testing.T) {
	v := feed(newView(), fixedState, sectionLog)
	v = press(v, "g", "j", " ") // expand prepare_executor
	if v.rows() != 7 {
		t.Fatalf("rows = %d", v.rows())
	}
	v = press(v, "z")
	// both finished sections folded: 7 lines minus 3 body lines.
	if got := v.rows(); got != 4 {
		t.Fatalf("rows after z = %d, want 4", got)
	}
	out := uitest.Strip(v.View(104, 12))
	if strings.Contains(out, "ok  ") || strings.Contains(out, "Using Docker") {
		t.Fatalf("folded bodies still visible:\n%s", out)
	}
}

func TestLogSearchNext(t *testing.T) {
	v := feed(newView(), fixedState, sectionLog)
	v = press(v, "g", "/")
	if !v.CapturingInput() {
		t.Fatal("search must capture input while typing")
	}
	v = press(v, "P", "A", "S", "S", "enter")
	if v.CapturingInput() {
		t.Fatal("enter must end typing")
	}
	if lineAt(v, v.cursor) != "PASS pkg two" {
		t.Fatalf("first match = %q", lineAt(v, v.cursor))
	}
	v = press(v, "n")
	if lineAt(v, v.cursor) != "PASS Job succeeded" {
		t.Fatalf("n = %q", lineAt(v, v.cursor))
	}
	v = press(v, "n") // wraps
	if lineAt(v, v.cursor) != "PASS pkg two" {
		t.Fatalf("n wrap = %q", lineAt(v, v.cursor))
	}
	v = press(v, "N")
	if lineAt(v, v.cursor) != "PASS Job succeeded" {
		t.Fatalf("N wrap = %q", lineAt(v, v.cursor))
	}
	if v.follow {
		t.Fatal("search jump upward must not leave follow on")
	}
}

func TestLogDoneAfterTerminal(t *testing.T) {
	var mu sync.Mutex
	states := []model.Status{model.StatusRunning, model.StatusSuccess, model.StatusSuccess}
	chunks := []string{"abc\n", "def\n", ""}
	var offsets []int64
	call := 0
	f := &gitlabtest.Fake{
		GetJobFn: func(_ context.Context, p string, id int) (model.JobState, error) {
			mu.Lock()
			defer mu.Unlock()
			if p != "g/p" || id != 104 {
				t.Errorf("GetJob(%q, %d)", p, id)
			}
			return model.JobState{ID: id, Status: states[min(call, 2)]}, nil
		},
		JobTraceFn: func(_ context.Context, _ string, _ int, off int64) ([]byte, int64, error) {
			mu.Lock()
			defer mu.Unlock()
			offsets = append(offsets, off)
			c := chunks[min(call, 2)]
			call++
			return []byte(c), off + int64(len(c)), nil
		},
	}
	v := New(newDeps(f), "g/p", 104, "unit").(*View)
	jobs := v.Subscriptions()
	if len(jobs) != 1 || jobs[0].Key != "trace:g/p:104" {
		t.Fatalf("subscriptions = %#v", jobs)
	}
	var dones []bool
	for range 3 {
		msg, done, err := jobs[0].Fetch(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		_, _ = v.Update(msg) // the offset advances on delivery
		tm := msg.(TraceMsg)
		if tm.Key != jobs[0].Key {
			t.Fatalf("key = %q", tm.Key)
		}
		dones = append(dones, done)
	}
	if fmt.Sprint(dones) != "[false false true]" {
		t.Fatalf("done sequence = %v, want [false false true]", dones)
	}
	if fmt.Sprint(offsets) != "[0 4 8]" {
		t.Fatalf("offsets = %v, want [0 4 8]", offsets)
	}
}

func TestLogLargeDoesNotReparse(t *testing.T) {
	v := feed(newView(), fixedState, manyLines(50000))
	_ = v.View(104, 12)
	before := v.doc.Parsed()
	chunk := "one more line\n"
	v = feed(v, fixedState, chunk)
	_ = v.View(104, 12)
	if grew := v.doc.Parsed() - before; grew > int64(2*len(chunk)) {
		t.Fatalf("parser processed %d bytes for a %d byte chunk", grew, len(chunk))
	}
	if v.rows() != 50001 {
		t.Fatalf("rows = %d", v.rows())
	}
}

func TestLogBinaryNoPanic(t *testing.T) {
	rng := rand.New(rand.NewSource(1)) //nolint:gosec // seeded for a reproducible test
	junk := make([]byte, 300<<10)
	_, _ = rng.Read(junk)
	long := bytes.Repeat([]byte("x"), 200<<10) // newline-free
	v := feed(newView(), fixedState, string(junk), string(long), "\x1b[2J\x1b[H\r\r\ttail\x00\n")
	for _, sz := range [][2]int{{104, 12}, {20, 3}, {1, 1}, {0, 0}, {200, 50}} {
		out := v.View(sz[0], sz[1])
		if sz[1] > 0 && strings.Count(out, "\n")+1 > sz[1] {
			t.Fatalf("%v: %d lines exceed height", sz, strings.Count(out, "\n")+1)
		}
		if strings.ContainsAny(uitest.Strip(out), "\x00\a\b") {
			t.Fatalf("control characters leaked in %v", sz)
		}
	}
	_ = press(v, "g", "G", "ctrl+u", "z", " ", "/", "x", "enter", "n", "N")
}

func TestLogRendersGolden(t *testing.T) {
	v := feed(newView(), fixedState, sectionLog)
	v = press(v, "g", "j", " ", "k")
	got := uitest.Strip(v.View(104, 12))
	uitest.Golden(t, "testdata/joblog_104.golden", got)
}

func TestLogPendingLineVanishes(t *testing.T) {
	v := feed(newView(), fixedState, "head\nbody\nprogress 50%")
	if v.rows() != 3 {
		t.Fatalf("rows = %d, want 3 with the pending line", v.rows())
	}
	v = feed(v, fixedState, "\r\x1b[0Ksection_end:3:s\r\x1b[0K\n")
	if got := len(v.doc.Lines()); got != 2 {
		t.Fatalf("doc lines = %d, want 2", got)
	}
	if v.rows() != 2 || v.cursor != 1 {
		t.Fatalf("rows=%d cursor=%d, want 2 and 1", v.rows(), v.cursor)
	}
	_ = v.View(104, 12)
	v = press(v, "/", "b", "o", "enter", "n", "N", "g", "G", "z", " ")
	_ = v.View(104, 12)
	v = feed(v, fixedState, "next\n")
	if got := strings.Join(texts(v), "|"); got != "head|body|next" {
		t.Fatalf("lines = %q", got)
	}
	_ = v.View(104, 12)
}

func TestLogTraceOffsetRangeStatuses(t *testing.T) {
	var offsets []int64
	// 206: advances; 416: (nil, off) keeps the offset; 200: full length, data sliced.
	steps := []struct {
		data string
		next int64
	}{{"abc\n", 4}, {"", 4}, {"def\n", 8}}
	call := 0
	f := &gitlabtest.Fake{JobTraceFn: func(_ context.Context, _ string, _ int, off int64) ([]byte, int64, error) {
		offsets = append(offsets, off)
		s := steps[call]
		call++
		return []byte(s.data), s.next, nil
	}}
	v := New(newDeps(f), "g/p", 104, "unit").(*View)
	for range 4 {
		if call == len(steps) {
			steps = append(steps, steps[2])
			steps[3].data, steps[3].next = "", 8
		}
		msg, _, err := v.Subscriptions()[0].Fetch(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		_, _ = v.Update(msg)
	}
	if fmt.Sprint(offsets) != "[0 4 4 8]" {
		t.Fatalf("offsets = %v, want [0 4 4 8]", offsets)
	}
}

func traceCmd(v *View, st model.JobState) tea.Msg {
	_, cmd := v.Update(TraceMsg{Key: v.key(), State: st})
	if cmd == nil {
		return nil
	}
	return cmd()
}

func TestLogNotifiesOnTransition(t *testing.T) {
	v := newView()
	run := fixedState
	if m := traceCmd(v, run); m != nil {
		t.Fatalf("running load notified: %#v", m)
	}
	done := fixedState
	done.Status = model.StatusSuccess
	m, ok := traceCmd(v, done).(ui.NotifyMsg)
	if !ok || !m.OK || m.Text != "✓ job unit passed" {
		t.Fatalf("got %#v", m)
	}
	if m := traceCmd(v, done); m != nil {
		t.Fatalf("repeat notified: %#v", m)
	}

	w := newView()
	traceCmd(w, run)
	done.Status = model.StatusFailed
	m, ok = traceCmd(w, done).(ui.NotifyMsg)
	if !ok || m.OK || m.Text != "✕ job unit failed" {
		t.Fatalf("got %#v", m)
	}

	f := newView()
	if m := traceCmd(f, done); m != nil {
		t.Fatalf("first load of finished job notified: %#v", m)
	}
}

func TestLogNotifiesAgainAfterRestart(t *testing.T) {
	v := newView()
	var got []ui.NotifyMsg
	for _, st := range []model.Status{model.StatusRunning, model.StatusSuccess, model.StatusRunning, model.StatusFailed} {
		s := fixedState
		s.Status = st
		if m, ok := traceCmd(v, s).(ui.NotifyMsg); ok {
			got = append(got, m)
		}
	}
	if len(got) != 2 || got[0].Text != "✓ job unit passed" || got[1].Text != "✕ job unit failed" {
		t.Fatalf("got %#v", got)
	}
}

func TestLogNotifyNamesStatus(t *testing.T) {
	for st, want := range map[model.Status]string{model.StatusCanceled: "✕ job unit canceled", model.StatusSkipped: "✕ job unit skipped"} {
		v := newView()
		traceCmd(v, fixedState)
		s := fixedState
		s.Status = st
		m, ok := traceCmd(v, s).(ui.NotifyMsg)
		if !ok || m.OK || m.Text != want {
			t.Fatalf("%s: got %#v", st, m)
		}
	}
}

func TestLogFinalSectionClosesOnTerminalFetch(t *testing.T) {
	const p = "2026-11-27T19:04:26.094884Z "
	v := newView()
	v = feed(v, fixedState, p+"00O section_start:10:a\r\x1b[0K\n"+p+"00O+\x1b[0KA\n"+p+"00O section_end:15:a\r\x1b[0K\n")
	if ls := v.doc.Lines(); len(ls) != 1 || ls[0].Duration != 0 {
		t.Fatalf("%+v", ls)
	}
	done := fixedState
	done.Status = model.StatusSuccess
	v = feed(v, done, "")
	if ls := v.doc.Lines(); len(ls) != 1 || ls[0].Duration != 5*time.Second {
		t.Fatalf("%+v", ls)
	}
}

type fakeClip struct {
	got []string
	err error
}

func (f *fakeClip) Copy(s string) error { f.got = append(f.got, s); return f.err }

// viewWith builds a view whose copies go to f.
func viewWith(f *fakeClip) *View {
	d := newDeps(&gitlabtest.Fake{})
	d.Clipboard = f
	v := New(d, "g/p", 104, "unit").(*View)
	nv, _ := v.Update(ui.ResizeMsg{Width: 104, Height: 12})
	return nv.(*View)
}

// pressYank presses y and returns the view and the message its cmd yields.
func pressYank(v *View) (*View, tea.Msg) {
	nv, cmd := v.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	var msg tea.Msg
	if cmd != nil {
		msg = cmd()
	}
	return nv.(*View), msg
}

func TestLogCopyLine(t *testing.T) {
	clip := &fakeClip{}
	v := feed(viewWith(clip), fixedState, "alpha\nbeta\ngamma\n")
	v = press(v, "g", "j")
	v, msg := pressYank(v)
	if len(clip.got) != 1 || clip.got[0] != "beta" {
		t.Fatalf("copied %q", clip.got)
	}
	if tm, ok := msg.(ui.ToastMsg); !ok || tm.Text != "copied 1 line" || tm.Action != telemetry.ActionCopyText {
		t.Fatalf("msg %#v", msg)
	}
	_ = v
}

func TestLogCopyNilClipboard(t *testing.T) {
	v := New(newDeps(&gitlabtest.Fake{}), "g/p", 104, "unit").(*View)
	nv, _ := v.Update(ui.ResizeMsg{Width: 104, Height: 12})
	v = feed(nv.(*View), fixedState, "alpha\n")
	v = press(v, "g")
	_, msg := pressYank(v)
	if tm, ok := msg.(ui.ToastMsg); !ok || tm.Text != "clipboard unavailable" {
		t.Fatalf("msg %#v", msg)
	}
}

func TestLogCopySelection(t *testing.T) {
	clip := &fakeClip{}
	v := feed(viewWith(clip), fixedState, "one\ntwo\nthree\nfour\n")
	v = press(v, "g", "v", "j", "j")
	if !v.CapturingInput() {
		t.Fatal("selection must capture esc")
	}
	v, msg := pressYank(v)
	if len(clip.got) != 1 || clip.got[0] != "one\ntwo\nthree" {
		t.Fatalf("copied %q", clip.got)
	}
	if tm, ok := msg.(ui.ToastMsg); !ok || tm.Text != "copied 3 lines" {
		t.Fatalf("msg %#v", msg)
	}
	if v.CapturingInput() {
		t.Fatal("y must leave selection mode")
	}
}

func TestLogCopyStripsANSI(t *testing.T) {
	clip := &fakeClip{}
	v := feed(viewWith(clip), fixedState, "\x1b[31;1mred\x1b[0m text\n")
	v = press(v, "g")
	pressYank(v)
	if len(clip.got) != 1 || clip.got[0] != "red text" {
		t.Fatalf("copied %q", clip.got)
	}
}

func TestLogCopyCap(t *testing.T) {
	clip := &fakeClip{}
	v := feed(viewWith(clip), fixedState, manyLines(1500))
	v = press(v, "g", "v", "G")
	_, msg := pressYank(v)
	if n := strings.Count(clip.got[0], "\n") + 1; n != 1000 {
		t.Fatalf("copied %d lines", n)
	}
	if tm, ok := msg.(ui.ToastMsg); !ok || tm.Text != "copied first 1000 lines" {
		t.Fatalf("msg %#v", msg)
	}
}

func TestLogCopyFoldedSectionCopiesHiddenLines(t *testing.T) {
	clip := &fakeClip{}
	v := feed(viewWith(clip), fixedState, sectionLog)
	v = press(v, "g", "v", "G")
	pressYank(v)
	if !strings.Contains(clip.got[0], "Using Docker executor") {
		t.Fatalf("hidden line missing: %q", clip.got[0])
	}
}

func TestLogCopyErrorToasts(t *testing.T) {
	clip := &fakeClip{}
	clip.err = fmt.Errorf("boom")
	v := feed(viewWith(clip), fixedState, "x\n")
	_, msg := pressYank(v)
	if tm, ok := msg.(ui.ToastMsg); !ok || !strings.Contains(tm.Text, "boom") {
		t.Fatalf("msg %#v", msg)
	}
}

func TestLogEscCancelsSelectionFirst(t *testing.T) {
	clip := &fakeClip{}
	v := feed(viewWith(clip), fixedState, "a\nb\nc\n")
	v = press(v, "g", "v", "j")
	if !v.CapturingInput() {
		t.Fatal("selection active must capture input so the shell forwards esc")
	}
	v = press(v, "esc")
	if v.CapturingInput() || v.selecting {
		t.Fatal("first esc must cancel the selection")
	}
	v, _ = pressYank(v)
	if v.selecting {
		t.Fatal("y without selection copies a line only")
	}
}

func TestLogCopyCapLongFirstLine(t *testing.T) {
	clip := &fakeClip{}
	v := viewWith(clip)
	v.copyMaxBytes = 101 // odd: the cut lands inside a 2-byte rune
	v = feed(v, fixedState, strings.Repeat("é", 200)+"\nnext\n")
	v = press(v, "g")
	_, msg := pressYank(v)
	got := clip.got[0]
	if len(got) != 100 || !utf8.ValidString(got) {
		t.Fatalf("len %d valid %v", len(got), utf8.ValidString(got))
	}
	if tm, ok := msg.(ui.ToastMsg); !ok || tm.Text != "copied first 1 line" {
		t.Fatalf("msg %#v", msg)
	}
}

func TestLogCopyLineOnFoldedHeader(t *testing.T) {
	clip := &fakeClip{}
	v := feed(viewWith(clip), fixedState, sectionLog)
	v = press(v, "g", "j") // folded header of prepare_executor
	pressYank(v)
	if strings.Contains(clip.got[0], "Using Docker executor") || strings.Contains(clip.got[0], "\n") {
		t.Fatalf("plain y copied more than the header: %q", clip.got[0])
	}
}

// actionFake records which job ids the retry and cancel calls received.
type actionFake struct {
	*gitlabtest.Fake
	retried, canceled int
}

func newActionFake() *actionFake {
	a := &actionFake{Fake: &gitlabtest.Fake{}}
	a.RetryJobFn = func(_ context.Context, _ string, jobID int) (model.JobState, error) {
		a.retried = jobID
		return model.JobState{ID: 205, Name: "unit", Status: model.StatusPending}, nil
	}
	a.CancelJobFn = func(_ context.Context, _ string, jobID int) (model.JobState, error) {
		a.canceled = jobID
		return model.JobState{ID: jobID, Name: "unit", Status: model.StatusCanceled}, nil
	}
	return a
}

// writableView is a job 104 view with a write-scoped token and one log line.
func writableView(f *gitlabtest.Fake) *View {
	d := newDeps(f)
	d.CanWrite = true
	return feed(New(d, "g/p", 104, "unit").(*View), fixedState, "line 1\n")
}

// update sends one key and returns the view and the messages of the command.
func update(v *View, key string) (*View, []tea.Msg) {
	nv, cmd := v.Update(uitest.Key(key))
	return nv.(*View), uitest.Msgs(cmd)
}

func TestLogReadOnlyBlocksRetryAndCancel(t *testing.T) {
	ro := feed(New(newDeps(newActionFake().Fake), "g/p", 104, "unit").(*View), fixedState, "line 1\n")
	for _, k := range []string{"r", "c"} {
		var msgs []tea.Msg
		ro, msgs = update(ro, k)
		if ro.CapturingInput() {
			t.Fatalf("read-only %q opened modal", k)
		}
		if len(msgs) != 1 || msgs[0] != (ui.ToastMsg{Text: "read-only token (needs api scope)"}) {
			t.Fatalf("read-only %q got %#v", k, msgs)
		}
	}
}

// Retry opens a confirm modal; "y" calls RetryJob(104), toasts and pushes the new job's log.
func TestLogRetryPushesNewJob(t *testing.T) {
	a := newActionFake()
	v := writableView(a.Fake)
	nv, cmd := v.Update(uitest.Key("r"))
	v = nv.(*View)
	if !v.CapturingInput() || cmd != nil {
		t.Fatalf("r should open confirm modal: capturing=%v", v.CapturingInput())
	}
	if out := uitest.Strip(v.View(104, 12)); !strings.Contains(out, "Retry job unit") {
		t.Fatalf("retry modal not rendered:\n%s", out)
	}
	v, msgs := update(v, "y")
	if v.CapturingInput() {
		t.Fatal("modal must close after confirm")
	}
	if a.retried != 104 {
		t.Fatalf("RetryJob got %d, want 104", a.retried)
	}
	var gotToast string
	var pushed ui.View
	for _, m := range msgs {
		switch tm := m.(type) {
		case ui.ToastMsg:
			gotToast = tm.Text
		case ui.PushMsg:
			pushed = tm.View
		}
	}
	wantAction(t, msgs, telemetry.ActionRetryJob)
	if gotToast != "retried job unit" || pushed == nil || pushed.Subscriptions()[0].Key != "trace:g/p:205" {
		t.Fatalf("expected retry toast + pushed new job log, got %#v", msgs)
	}
}

// A retry that returns the same job id emits RefreshMsg instead of PushMsg.
func TestLogRetrySameJobRefreshes(t *testing.T) {
	a := newActionFake()
	a.RetryJobFn = func(_ context.Context, _ string, jobID int) (model.JobState, error) {
		return model.JobState{ID: jobID, Name: "unit"}, nil
	}
	_, msgs := update(press(writableView(a.Fake), "r"), "enter")
	var gotRefresh bool
	for _, m := range msgs {
		_, refresh := m.(ui.RefreshMsg)
		gotRefresh = gotRefresh || refresh
		if _, ok := m.(ui.PushMsg); ok {
			t.Fatalf("should not push when new job ID == old job ID: %#v", msgs)
		}
	}
	if !gotRefresh {
		t.Fatalf("expected RefreshMsg when no new job ID returned, got %#v", msgs)
	}
}

// Cancel opens a confirm modal; "y" calls CancelJob(104), toasts and refreshes.
func TestLogCancelRunningJob(t *testing.T) {
	a := newActionFake()
	v := press(writableView(a.Fake), "c")
	if !v.CapturingInput() {
		t.Fatal("c should open confirm modal")
	}
	_, msgs := update(v, "y")
	if a.canceled != 104 {
		t.Fatalf("CancelJob got %d, want 104", a.canceled)
	}
	var gotToast string
	var gotRefresh bool
	for _, m := range msgs {
		switch tm := m.(type) {
		case ui.ToastMsg:
			gotToast = tm.Text
		case ui.RefreshMsg:
			gotRefresh = true
		}
	}
	if gotToast != "canceled job unit" || !gotRefresh {
		t.Fatalf("expected cancel toast + RefreshMsg, got %#v", msgs)
	}
	wantAction(t, msgs, telemetry.ActionCancelJob)
}

// Canceling a terminal job refuses with a toast and no modal.
func TestLogCancelTerminalJobRefuses(t *testing.T) {
	done := fixedState
	done.Status = model.StatusSuccess
	v := feed(writableView(newActionFake().Fake), done, "")
	v, msgs := update(v, "c")
	if v.CapturingInput() {
		t.Fatal("terminal job must not open cancel modal")
	}
	if len(msgs) != 1 || msgs[0] != (ui.ToastMsg{Text: "job unit is not cancelable"}) {
		t.Fatalf("expected not-cancelable toast, got %#v", msgs)
	}
}

// gitlabLog has the section names a real GitLab runner emits.
const gitlabLog = "\x1b[0Ksection_start:1000:prepare_executor\r\x1b[0KPreparing the \"docker\" executor\n" +
	"Using Docker executor\n" +
	"\x1b[0Ksection_end:1003:prepare_executor\r\x1b[0K\n" +
	"\x1b[0Ksection_start:1003:get_sources\r\x1b[0KGetting source from Git repository\n" +
	"fetching\n" +
	"\x1b[0Ksection_end:1005:get_sources\r\x1b[0K\n" +
	"\x1b[0Ksection_start:1005:step_script\r\x1b[0K$ make test\n" +
	"ok\n" +
	"\x1b[0Ksection_end:1030:step_script\r\x1b[0K\n" +
	"\x1b[0Ksection_start:1030:archive_cache\r\x1b[0KSaving cache for successful job\n" +
	"saved\n" +
	"\x1b[0Ksection_end:1033:archive_cache\r\x1b[0K\n" +
	"\x1b[0Ksection_start:1033:custom_thing\r\x1b[0KCustom\n" +
	"x\n"

func headerLines(v *View, w, h int) []string { return strings.Split(uitest.Strip(v.View(w, h)), "\n") }

func TestJobLogHeaderPillAndPairs(t *testing.T) {
	v := feed(newView(), fixedState, sectionLog)
	l := headerLines(v, 120, 12)[0]
	for _, want := range []string{" ◐ running ", "unit", "#104", "stage test", "runner runner-1", "duration 1:23"} {
		if !strings.Contains(l, want) {
			t.Errorf("status line %q lacks %q", l, want)
		}
	}
	if !strings.Contains(v.View(120, 12), theme.StatusIcon(model.StatusRunning, 0)) {
		t.Error("running pill has no spinner")
	}
	done := fixedState
	done.Status = model.StatusSuccess
	l = headerLines(feed(newView(), done, sectionLog), 120, 12)[0]
	if !strings.Contains(l, " ✓ passed ") {
		t.Errorf("status line %q lacks the passed pill", l)
	}
}

func TestJobLogHeaderDropOrder(t *testing.T) {
	st := fixedState
	st.Runner = "runner-with-a-long-name-17"
	v := feed(newView(), st, sectionLog)
	cases := []struct {
		width         int
		runner, stage bool
	}{{140, true, true}, {80, false, true}, {50, false, false}}
	for _, c := range cases {
		l := headerLines(v, c.width, 12)[0]
		if got := strings.Contains(l, "runner"); got != c.runner {
			t.Errorf("width %d: runner shown = %v in %q", c.width, got, l)
		}
		if got := strings.Contains(l, "stage"); got != c.stage {
			t.Errorf("width %d: stage shown = %v in %q", c.width, got, l)
		}
		if !strings.Contains(l, "duration") && c.width >= 80 {
			t.Errorf("width %d: duration dropped in %q", c.width, l)
		}
		if w := ansi.StringWidth(l); w > c.width {
			t.Errorf("width %d: line is %d wide", c.width, w)
		}
	}
}

func TestJobLogHeaderLongError(t *testing.T) {
	v := feed(newView(), fixedState, sectionLog)
	nv, _ := v.Update(poller.ErrMsg{Key: v.key(), Err: errors.New(strings.Repeat("boom ", 30))})
	l := headerLines(nv.(*View), 80, 12)[0]
	if w := ansi.StringWidth(l); w > 80 {
		t.Errorf("line is %d wide", w)
	}
	if !strings.Contains(l, "⚠") || !strings.HasSuffix(l, "● LIVE") || !strings.Contains(l, "running") {
		t.Errorf("long error hides parts: %q", l)
	}
}

func TestJobLogFailedSectionWithoutScript(t *testing.T) {
	bad := fixedState
	bad.Status = model.StatusFailed
	log := "\x1b[0Ksection_start:1000:get_sources\r\x1b[0KGetting\nfatal\n\x1b[0Ksection_end:1002:get_sources\r\x1b[0K\n" +
		"\x1b[0Ksection_start:1002:cleanup_file_variables\r\x1b[0KCleaning\n\x1b[0Ksection_end:1003:cleanup_file_variables\r\x1b[0K\n" +
		"ERROR: Job failed\n"
	v := press(feed(newView(), bad, log), "G")
	if l := headerLines(v, 160, 12)[1]; !strings.Contains(l, "✕ sources") || strings.Contains(l, "✕ cleanup") {
		t.Errorf("strip %q", l)
	}
}

func TestJobLogLiveIndicator(t *testing.T) {
	v := feed(newView(), fixedState, sectionLog)
	if l := headerLines(v, 120, 12)[0]; !strings.HasSuffix(l, "● LIVE") {
		t.Errorf("live: %q", l)
	}
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })
	a := v.View(120, 12)
	nv, _ := v.Update(ui.TickMsg{Frame: liveBlink})
	if b := nv.(*View).View(120, 12); a == b {
		t.Error("LIVE dot does not change with the frame")
	}
	v = press(v, "k")
	if l := headerLines(v, 120, 12)[0]; !strings.HasSuffix(l, "‖ paused") {
		t.Errorf("paused: %q", l)
	}
	done := fixedState
	done.Status = model.StatusSuccess
	v = feed(newView(), done, sectionLog)
	if l := headerLines(v, 120, 12)[0]; !strings.HasSuffix(l, "■ end of log") {
		t.Errorf("end: %q", l)
	}
}

func TestJobLogSectionStrip(t *testing.T) {
	v := feed(newView(), fixedState, gitlabLog)
	v = press(v, "g")
	// Cursor on the get_sources header (second section).
	v = press(v, "]")
	strip2 := func(v *View, w int) string { return headerLines(v, w, 14)[1] }
	l := strip2(v, 160)
	for _, want := range []string{"✓ prepare 0:03", "◐ sources 0:02", "○ script", "○ save", "○ custom"} {
		if !strings.Contains(l, want) {
			t.Errorf("strip %q lacks %q", l, want)
		}
	}
	if !strings.Contains(l, " › ") {
		t.Errorf("strip %q has no separators", l)
	}
	// Narrow: the current section stays, both ends are elided.
	v = press(v, "]")
	l = strip2(v, 60)
	if !strings.Contains(l, "script") || !strings.Contains(l, "…") {
		t.Errorf("narrow strip %q lacks the current section or an ellipsis", l)
	}
	if strings.Contains(l, "prepare") {
		t.Errorf("narrow strip %q should have cut the first section", l)
	}
	if ansi.StringWidth(l) > 60 {
		t.Errorf("strip is %d wide", ansi.StringWidth(l))
	}
	// The failed section carries a cross.
	bad := fixedState
	bad.Status = model.StatusFailed
	fv := press(feed(newView(), bad, gitlabLog), "G")
	if l := strip2(fv, 160); !strings.Contains(l, "✕ script") {
		t.Errorf("failed strip %q lacks the failing section", l)
	}
}

func TestJobLogSparkline(t *testing.T) {
	if got := sparkline([]int64{0, 10, 80}); got != "     ▁▂█" {
		t.Errorf("sparkline = %q", got)
	}
	v := newView()
	for i := 1; i <= 10; i++ {
		v = feed(v, fixedState, strings.Repeat("x", i)+"\n")
	}
	if len(v.deltas) != sparkCells {
		t.Fatalf("deltas = %v, want the last %d", v.deltas, sparkCells)
	}
	l := headerLines(v, 120, 12)[1]
	if !strings.Contains(l, "▃▄▄▅▆▆▇█ +0.0 KB") {
		t.Errorf("strip right side %q", l)
	}
	if !strings.Contains(l, "trace 0.1 KB") {
		t.Errorf("strip right side %q lacks the trace size", l)
	}
}

func TestJobLogSectionJump(t *testing.T) {
	v := feed(newView(), fixedState, gitlabLog)
	v = press(v, "g", "]") // from the first header to the second
	if got := lineAt(v, v.cursor); got != "Getting source from Git repository" {
		t.Fatalf("] -> %q", got)
	}
	if v.follow {
		t.Error("] must turn follow off")
	}
	v = press(v, "[", "[") // back to the first header, then clamp
	if got := lineAt(v, v.cursor); got != "Preparing the \"docker\" executor" {
		t.Fatalf("[ -> %q", got)
	}
	// Folded sections are still reachable, and their hidden lines are skipped.
	v = press(v, " ", "]")
	if got := lineAt(v, v.cursor); got != "Getting source from Git repository" {
		t.Fatalf("] over folded -> %q", got)
	}
	for range 10 {
		v = press(v, "]")
	}
	if got := lineAt(v, v.cursor); got != "Custom" {
		t.Fatalf("] clamps at the last header, got %q", got)
	}
	v = press(v, "f", "[")
	if v.follow {
		t.Error("[ must turn follow off")
	}
	v = press(v, "[", "[", "[", "[", "[", "[")
	if got := lineAt(v, v.cursor); got != "Preparing the \"docker\" executor" {
		t.Fatalf("[ clamps at the first header, got %q", got)
	}
}

func TestJobLogWidths(t *testing.T) {
	v := feed(newView(), fixedState, gitlabLog)
	for _, w := range []int{1, 2, 80, 118, 200} {
		for _, h := range []int{3, 5, 24} {
			lines := strings.Split(v.View(w, h), "\n")
			if len(lines) > h {
				t.Errorf("%dx%d: %d lines", w, h, len(lines))
			}
			for _, l := range lines {
				if ansi.StringWidth(l) > w {
					t.Errorf("%dx%d: line %q is %d wide", w, h, uitest.Strip(l), ansi.StringWidth(l))
				}
			}
		}
	}
}

func TestJobLogThemeAndSummary(t *testing.T) {
	t.Cleanup(func() { _ = theme.Apply("") })
	if err := theme.Apply("tech-innovation"); err != nil {
		t.Fatal(err)
	}
	v := feed(newView(), fixedState, gitlabLog)
	if l := headerLines(v, 120, 12); !strings.Contains(l[0], "running") || !strings.Contains(l[1], "prepare") {
		t.Errorf("header under theme: %q", l)
	}
	if got := uitest.Strip(v.Summary(40)); got != "● following" {
		t.Errorf("summary = %q", got)
	}
	if got := uitest.Strip(press(v, "f").Summary(40)); got != "○ follow off" {
		t.Errorf("summary = %q", got)
	}
}

func TestJobLogDroppedChunkRefetched(t *testing.T) {
	var offsets []int64
	f := &gitlabtest.Fake{JobTraceFn: func(_ context.Context, _ string, _ int, off int64) ([]byte, int64, error) {
		offsets = append(offsets, off)
		return []byte("abc\n"), off + 4, nil
	}}
	v := New(newDeps(f), "g/p", 104, "unit").(*View)
	fetch := v.Subscriptions()[0].Fetch
	dropped, _, _ := fetch(context.Background()) // never delivered
	again, _, _ := fetch(context.Background())
	if fmt.Sprint(offsets) != "[0 0]" {
		t.Fatalf("offsets = %v, want the dropped chunk refetched from 0", offsets)
	}
	_ = dropped
	nv, _ := v.Update(again)
	v = nv.(*View)
	// A late duplicate of the first chunk must not be appended twice.
	nv, _ = v.Update(dropped)
	v = nv.(*View)
	if got := v.doc.Bytes(); got != 4 {
		t.Fatalf("doc bytes = %d, want 4", got)
	}
	_, _, _ = fetch(context.Background())
	if offsets[2] != 4 {
		t.Fatalf("third fetch offset = %d, want 4", offsets[2])
	}
}

func traceFake(offsets *[]int64) *gitlabtest.Fake {
	return &gitlabtest.Fake{JobTraceFn: func(_ context.Context, _ string, _ int, off int64) ([]byte, int64, error) {
		*offsets = append(*offsets, off)
		return []byte("abc\n"), off + 4, nil
	}}
}

func TestJobLogChunkDeliveredTwiceAppendsOnce(t *testing.T) {
	var offs []int64
	v := New(newDeps(traceFake(&offs)), "g/p", 104, "unit").(*View)
	msg, _, _ := v.Subscriptions()[0].Fetch(context.Background())
	v.Update(msg)
	v.Update(msg)
	if got := v.doc.Bytes(); got != 4 {
		t.Fatalf("doc bytes = %d, want 4", got)
	}
	if got := v.offset.Load(); got != 4 {
		t.Fatalf("offset = %d, want 4", got)
	}
}

func TestJobLogOutOfOrderChunkIgnored(t *testing.T) {
	var offs []int64
	v := New(newDeps(traceFake(&offs)), "g/p", 104, "unit").(*View)
	fetch := v.Subscriptions()[0].Fetch
	first, _, _ := fetch(context.Background()) // From 0
	v.Update(first)
	second, _, _ := fetch(context.Background()) // From 4
	third := second.(TraceMsg)
	third.From, third.Next = 8, 12 // a chunk that skips ahead
	v.Update(third)
	if got := v.offset.Load(); got != 4 {
		t.Fatalf("offset = %d after out-of-order chunk, want 4", got)
	}
	v.Update(second)
	if got := v.offset.Load(); got != 8 {
		t.Fatalf("offset = %d, want 8", got)
	}
	if got := v.doc.Bytes(); got != 8 {
		t.Fatalf("doc bytes = %d, want 8", got)
	}
}

func TestJobLogChunkAfterRefreshNotDuplicated(t *testing.T) {
	var offs []int64
	v := New(newDeps(traceFake(&offs)), "g/p", 104, "unit").(*View)
	inflight, _, _ := v.Subscriptions()[0].Fetch(context.Background()) // started before refresh
	v.Update(ui.RefreshMsg{})                                          // a view ignores it; the shell resubscribes
	fresh, _, _ := v.Subscriptions()[0].Fetch(context.Background())    // new poller fetch, same offset
	v.Update(inflight)
	v.Update(fresh) // same From as the delivered one: must be dropped
	if got := v.doc.Bytes(); got != 4 {
		t.Fatalf("doc bytes = %d, want 4 (no duplicated lines)", got)
	}
}

// viewState is the comparable part of a View that rendering must not change.
type viewState struct {
	width, height, cursor, top, rows int
	follow, selecting, searching     bool
	input, query, notice             string
	offset                           int64
}

func stateOf(v *View) viewState {
	return viewState{
		v.width, v.height, v.cursor, v.top, v.rows(),
		v.follow, v.selecting, v.searching,
		v.input, v.query, v.notice, v.offset.Load(),
	}
}

func TestJobLogViewIsPure(t *testing.T) {
	// The cursor sits at the bottom of a log longer than any window, and the
	// render sizes differ from the last ResizeMsg.
	v := feed(newView(), fixedState, manyLines(200))
	v = press(v, "g", "/", "7", "enter")
	for _, size := range [][2]int{{104, 12}, {60, 5}, {30, 40}} {
		before := stateOf(v)
		first := v.View(size[0], size[1])
		if after := stateOf(v); after != before {
			t.Fatalf("%v: View changed state\nbefore %+v\nafter  %+v", size, before, after)
		}
		if second := v.View(size[0], size[1]); second != first {
			t.Fatalf("%v: View is not repeatable", size)
		}
	}
}

func TestJobLogScrollsOnUpdate(t *testing.T) {
	v := feed(newView(), fixedState, manyLines(200)) // follow: cursor at the bottom
	if body := v.bodyHeight(12); v.cursor < v.top || v.cursor >= v.top+body {
		t.Fatalf("cursor %d outside window [%d,%d)", v.cursor, v.top, v.top+body)
	}
	v = press(v, "g")
	if v.top != 0 {
		t.Fatalf("top = %d after g, want 0", v.top)
	}
}

func TestLogCopyDropsControlsKeepsTabs(t *testing.T) {
	clip := &fakeClip{}
	v := feed(viewWith(clip), fixedState, "a\a\b\u009b\u202e\x00b\tc\n")
	v = press(v, "g")
	pressYank(v)
	if len(clip.got) != 1 || clip.got[0] != "ab\tc" {
		t.Fatalf("copied %q", clip.got)
	}
}

func pollToasts(t *testing.T, v *View, fetch func(context.Context) (tea.Msg, bool, error), n int) (*View, []ui.ToastMsg) {
	t.Helper()
	var toasts []ui.ToastMsg
	for range n {
		msg, done, err := fetch(context.Background())
		if err != nil || done {
			t.Fatalf("poll before cap: done=%v err=%v", done, err)
		}
		nv, cmd := v.Update(msg)
		v = nv.(*View)
		for _, m := range uitest.Msgs(cmd) {
			if tm, ok := m.(ui.ToastMsg); ok {
				toasts = append(toasts, tm)
			}
		}
	}
	return v, toasts
}

func TestJobLogCapStopsPollingAndToastsOnce(t *testing.T) {
	var calls int
	f := &gitlabtest.Fake{
		GetJobFn: func(_ context.Context, _ string, _ int) (model.JobState, error) {
			calls++
			return fixedState, nil
		},
		JobTraceFn: func(_ context.Context, _ string, _ int, off int64) ([]byte, int64, error) {
			calls++
			return []byte("line\n"), off + 5, nil
		},
	}
	v := New(newDeps(f), "g/p", 104, "unit").(*View)
	v.doc.SetMaxBytes(12)
	fetch := v.Subscriptions()[0].Fetch
	v, toasts := pollToasts(t, v, fetch, 3)

	if v.doc.Bytes() != 12 || !v.doc.Truncated() {
		t.Fatalf("bytes=%d truncated=%v, want 12 and true", v.doc.Bytes(), v.doc.Truncated())
	}
	if subs := v.Subscriptions(); len(subs) != 0 {
		t.Fatalf("Subscriptions() = %v, want empty", subs)
	}
	if v.follow {
		t.Fatal("follow must turn off when log is truncated")
	}
	if len(toasts) != 1 || toasts[0].Text != "log truncated at 256 MiB" {
		t.Fatalf("toasts = %#v, want one truncation toast", toasts)
	}

	beforeCalls := calls
	msg, done, err := fetch(context.Background())
	if err != nil || !done || msg != nil || calls != beforeCalls {
		t.Fatalf("post-cap fetch: msg=%#v done=%v err=%v calls=%d->%d", msg, done, err, beforeCalls, calls)
	}

	// Extra TraceMsg after cap must neither grow the doc nor repeat the toast.
	_, cmd := v.Update(TraceMsg{Key: v.key(), Chunk: []byte("extra\n"), State: fixedState, From: v.offset.Load(), Next: v.offset.Load() + 6})
	if len(uitest.Msgs(cmd)) != 0 || v.doc.Bytes() != 12 {
		t.Fatalf("extra message after cap produced %#v, bytes=%d", uitest.Msgs(cmd), v.doc.Bytes())
	}
}

func TestJobLogTruncatedBlocksFollowAndLateErrors(t *testing.T) {
	v := newView()
	v.doc.SetMaxBytes(12)
	v = feed(v, fixedState, "one\ntwo\nthree\n")
	if !v.truncated || v.follow {
		t.Fatalf("expected truncated=true follow=false, got %v %v", v.truncated, v.follow)
	}
	for _, k := range []string{"g", "G", "end", "f"} {
		v = press(v, k)
		if v.follow {
			t.Fatalf("key %q must not re-enable follow after truncation", k)
		}
	}
	if l := headerLines(v, 120, 12)[0]; strings.Contains(l, "● LIVE") {
		t.Fatalf("truncated header must not show LIVE: %q", l)
	}
	nv, _ := v.Update(poller.ErrMsg{Key: v.key(), Err: errors.New("late failure")})
	v = nv.(*View)
	if v.err != nil {
		t.Fatalf("late poller error stuck after truncation: %v", v.err)
	}
}

func TestJobLogCapWithTerminalBatchesToastAndNotify(t *testing.T) {
	v := newView()
	v.doc.SetMaxBytes(8)
	v = feed(v, fixedState, "abcd")
	done := fixedState
	done.Status = model.StatusSuccess
	_, cmd := v.Update(TraceMsg{Key: v.key(), Chunk: []byte("efghij"), State: done})
	msgs := uitest.Msgs(cmd)
	var gotToast, gotNotify bool
	for _, m := range msgs {
		switch tm := m.(type) {
		case ui.ToastMsg:
			gotToast = tm.Text == "log truncated at 256 MiB"
		case ui.NotifyMsg:
			gotNotify = tm.OK && tm.Text == "✓ job unit passed"
		}
	}
	if !gotToast || !gotNotify {
		t.Fatalf("expected both truncation toast and finish notify, got %#v", msgs)
	}
}

func TestJobLogHTTP200DoesNotDoubleDoc(t *testing.T) {
	var mu sync.Mutex
	body := "one\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/trace") {
			mu.Lock()
			b := body
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(b))
			return
		}
		_, _ = w.Write([]byte(`{"id":104,"name":"unit","stage":"test","status":"running","duration":5,"runner":{"id":1,"description":"r1"},"pipeline":{"id":1,"iid":7,"project_id":1}}`))
	}))
	t.Cleanup(srv.Close)

	c, err := gitlab.New(srv.URL, "glpat-test", gitlab.WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatal(err)
	}
	v := New(ui.Deps{Client: c, Context: config.Context{Name: "t", Host: "gitlab.com"}, Project: "g/p"}, "g/p", 104, "unit").(*View)
	fetch := v.Subscriptions()[0].Fetch

	steps := []struct {
		body      string
		wantLines string
		wantBytes int64
	}{
		{"one\n", "one", 4},
		{"one\ntwo\n", "one|two", 8},               // growing 200 slices suffix only
		{"one\ntwo\n", "one|two", 8},               // repeated identical 200 appends nothing
		{"one\n", "one|two", 8},                    // shorter 200 appends nothing and keeps offset
		{"one\ntwo\nthree\n", "one|two|three", 14}, // grows past prior offset without doubling
	}
	for i, s := range steps {
		mu.Lock()
		body = s.body
		mu.Unlock()
		msg, _, err := fetch(context.Background())
		if err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
		nv, _ := v.Update(msg)
		v = nv.(*View)
		if got := strings.Join(texts(v), "|"); got != s.wantLines || v.doc.Bytes() != s.wantBytes {
			t.Fatalf("step %d: lines=%q bytes=%d, want %q and %d", i, got, v.doc.Bytes(), s.wantLines, s.wantBytes)
		}
	}
}

func TestJobLogServerCapToastsStopsAndIsNotComplete(t *testing.T) {
	done := fixedState
	done.Status = model.StatusSuccess
	f := &gitlabtest.Fake{
		GetJobFn: func(context.Context, string, int) (model.JobState, error) { return done, nil },
		JobTraceFn: func(_ context.Context, _ string, _ int, off int64) ([]byte, int64, error) {
			return []byte("line\n"), off + 5, gitlab.ErrTraceCapped
		},
	}
	v := New(newDeps(f), "g/p", 105, "unit").(*View)
	fetch := v.Subscriptions()[0].Fetch
	msg, finished, err := fetch(context.Background())
	if err != nil || finished {
		t.Fatalf("capped fetch: done=%v err=%v (the message must be applied before polling ends)", finished, err)
	}
	nv, cmd := v.Update(msg)
	v = nv.(*View)
	var toasts []string
	for _, m := range uitest.Msgs(cmd) {
		if tm, ok := m.(ui.ToastMsg); ok {
			toasts = append(toasts, tm.Text)
		}
	}
	if len(toasts) != 1 || toasts[0] != "log truncated at 64 MiB" {
		t.Fatalf("toasts = %v", toasts)
	}
	if !v.truncated || v.follow || len(v.Subscriptions()) != 0 || !v.doc.Truncated() {
		t.Fatalf("truncated=%v follow=%v subs=%d", v.truncated, v.follow, len(v.Subscriptions()))
	}
	if v.doc.Bytes() != 5 {
		t.Fatalf("the bytes read before the cap must be kept, got %d", v.doc.Bytes())
	}
	if _, finished, _ := fetch(context.Background()); !finished {
		t.Fatal("the poll must end after the capped message was applied")
	}
}

func TestJobLogServerCapOnRunningJobKeepsPollingUntilTerminal(t *testing.T) {
	f := &gitlabtest.Fake{}
	v := New(newDeps(f), "g/p", 106, "unit").(*View)
	toasts := func(cmd tea.Cmd) (out []string, notified bool) {
		for _, m := range uitest.Msgs(cmd) {
			switch tm := m.(type) {
			case ui.ToastMsg:
				out = append(out, tm.Text)
			case ui.NotifyMsg:
				notified = true
			}
		}
		return
	}
	nv, cmd := v.Update(TraceMsg{Key: v.key(), Chunk: []byte("line\n"), State: fixedState, From: 0, Next: 5, Capped: true})
	v = nv.(*View)
	if got, _ := toasts(cmd); len(got) != 1 || got[0] != "log truncated at 64 MiB" {
		t.Fatalf("toasts = %v", got)
	}
	if v.truncated || len(v.Subscriptions()) != 1 || v.doc.Truncated() {
		t.Fatal("a running job must keep polling after the cap")
	}
	nv, cmd = v.Update(TraceMsg{Key: v.key(), State: fixedState, From: 5, Next: 5, Capped: true})
	v = nv.(*View)
	if got, _ := toasts(cmd); len(got) != 0 {
		t.Fatalf("the cap toast must show once, got %v", got)
	}
	done := fixedState
	done.Status = model.StatusSuccess
	nv, cmd = v.Update(TraceMsg{Key: v.key(), State: done, From: 5, Next: 5, Capped: true})
	v = nv.(*View)
	got, notified := toasts(cmd)
	if len(got) != 0 || !notified {
		t.Fatalf("terminal: toasts=%v notified=%v, want the finish notice only", got, notified)
	}
	if !v.truncated || len(v.Subscriptions()) != 0 {
		t.Fatal("a terminal job with a capped log is cut for good")
	}
}

func wantAction(t *testing.T, msgs []tea.Msg, action string) {
	t.Helper()
	if got := viewtest.ToastActions(msgs); !slices.Equal(got, []string{action}) {
		t.Fatalf("toast actions = %v, want [%s]", got, action)
	}
}

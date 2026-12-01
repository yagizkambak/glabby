package ui

import (
	"context"
	"errors"
	"reflect"
	"regexp"
	"sort"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

type recorder struct{ screens, actions []string }

func (r *recorder) Screen(n string) { r.screens = append(r.screens, n) }
func (r *recorder) Action(n string) { r.actions = append(r.actions, n) }

func TestTelemetryHooksCountScreensAndActions(t *testing.T) {
	screenKeys["ui"] = "ui" // the test's own fake view lives in this package
	defer delete(screenKeys, "ui")
	rec := &recorder{}
	mod := Module{Name: "x", New: func(Deps) View { return &fakeView{} }}
	sh := NewShell(Deps{Telemetry: rec}, []Module{mod}, "x", nil)
	sh.Update(PushMsg{View: &fakeView{}})
	sh.Update(ReplaceMsg{View: &fakeView{}})
	sh.Update(PopMsg{}) // going back is not an open
	sh.Update(ToastMsg{Text: "ok", Action: "retry_job"})
	if len(rec.screens) != 3 || rec.screens[0] != "ui" || len(rec.actions) != 1 || rec.actions[0] != "retry_job" {
		t.Fatalf("screens %v actions %v", rec.screens, rec.actions)
	}
}

func TestTelemetryNilRecorderIsSafe(_ *testing.T) {
	mod := Module{Name: "x", New: func(Deps) View { return &fakeView{} }}
	sh := NewShell(Deps{}, []Module{mod}, "x", nil)
	sh.Update(PushMsg{View: &fakeView{}})
	sh.Update(ToastMsg{Text: "ok", Action: "retry_job"})
}

// deliver runs msg, expanding batches and sequences, and feeds the rest to sh.
func deliver(sh *Shell, msg tea.Msg) {
	if msg == nil {
		return
	}
	var cmds []tea.Cmd
	if b, ok := msg.(tea.BatchMsg); ok {
		cmds = b
	} else if rv := reflect.ValueOf(msg); rv.Type().ConvertibleTo(cmdSliceType) {
		cmds, _ = rv.Convert(cmdSliceType).Interface().([]tea.Cmd)
	} else {
		sh.Update(msg)
		return
	}
	for _, c := range cmds {
		if c != nil {
			deliver(sh, c())
		}
	}
}

type fakeClip struct{ err error }

func (f fakeClip) Copy(string) error { return f.err }

func TestWriteAndCopyCountOnSuccessOnly(t *testing.T) {
	rec := &recorder{}
	mod := Module{Name: "x", New: func(Deps) View { return &fakeView{} }}
	sh := NewShell(Deps{Telemetry: rec}, []Module{mod}, "x", nil)
	ok := func(context.Context) error { return nil }
	bad := func(context.Context) error { return errors.New("403") }
	deliver(sh, WriteAction("retry_job", "retried", bad)())
	deliver(sh, CopyAction("copy_text", fakeClip{err: errors.New("no")}, "t", "copied")())
	deliver(sh, CopyAction("copy_text", nil, "t", "copied")())
	if len(rec.actions) != 0 {
		t.Fatalf("failures were counted: %v", rec.actions)
	}
	deliver(sh, WriteAction("retry_job", "retried", ok)())
	deliver(sh, WriteCmd("plain", ok)())
	deliver(sh, CopyAction("copy_text", fakeClip{}, "t", "copied")())
	if len(rec.actions) != 2 || rec.actions[0] != "retry_job" || rec.actions[1] != "copy_text" {
		t.Fatalf("actions = %v", rec.actions)
	}
}

// A view from a package that is not a known screen is not counted at all.
func TestTelemetryUnknownViewPackageIsNotCounted(t *testing.T) {
	rec := &recorder{}
	mod := Module{Name: "x", New: func(Deps) View { return &fakeView{} }}
	sh := NewShell(Deps{Telemetry: rec}, []Module{mod}, "x", nil)
	sh.Update(PushMsg{View: &fakeView{}})
	if len(rec.screens) != 0 {
		t.Fatalf("counted %v", rec.screens)
	}
}

func TestScreenNamesAreSortedAndFitTheContract(t *testing.T) {
	names := ScreenNames()
	if len(names) != len(screenKeys) || !sort.StringsAreSorted(names) {
		t.Fatalf("names %v", names)
	}
	for _, n := range names {
		if !regexp.MustCompile(`^[a-z_]{1,32}$`).MatchString(n) {
			t.Errorf("screen name %q breaks the key pattern", n)
		}
	}
}

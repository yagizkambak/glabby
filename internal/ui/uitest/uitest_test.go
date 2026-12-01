package uitest

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestGoldenMatchesAndUpdates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sample.golden")
	if err := os.WriteFile(path, []byte("hello\nworld"), 0o600); err != nil {
		t.Fatal(err)
	}

	Golden(t, path, "hello\nworld")

	prev := *update
	t.Cleanup(func() { *update = prev })
	*update = true

	Golden(t, path, "updated\ncontent")
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "updated\ncontent" {
		t.Fatalf("golden after -update = %q, want %q", string(got), "updated\ncontent")
	}

	*update = false
	Golden(t, path, "updated\ncontent")
}

func TestAssertFitsAndBoundsCheck(t *testing.T) {
	styled := "\x1b[32m12345\x1b[0m"
	AssertFits(t, styled+"\nabc", 5, 2)
	// h <= 0 skips the height check while still checking width.
	AssertFits(t, "123\n456\n789", 3, 0)

	cases := []struct {
		name string
		out  string
		w, h int
		errs int
	}{
		{name: "exact fit", out: "1234\n5678", w: 4, h: 2, errs: 0},
		{name: "ansi ignored for width", out: styled, w: 5, h: 1, errs: 0},
		{name: "line too wide", out: "123456\nok", w: 5, h: 2, errs: 1},
		{name: "too tall", out: "a\nb\nc", w: 5, h: 2, errs: 1},
		{name: "too wide and too tall", out: "abcdef\nghi\njkl", w: 5, h: 2, errs: 2},
		{name: "zero height skips height check", out: "a\nb\nc", w: 1, h: 0, errs: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := checkFits(tc.out, tc.w, tc.h); len(got) != tc.errs {
				t.Fatalf("checkFits(%q, %d, %d) = %v (%d errs), want %d", tc.out, tc.w, tc.h, got, len(got), tc.errs)
			}
		})
	}
}

func TestStripRemovesANSI(t *testing.T) {
	in := "\x1b[38;2;255;0;0mhello\x1b[0m \x1b[1mworld\x1b[0m"
	if got := Strip(in); got != "hello world" {
		t.Fatalf("Strip = %q, want %q", got, "hello world")
	}
}

func TestMsgsUnpacksNilBatchAndSequence(t *testing.T) {
	if got := Msgs(nil); len(got) != 0 {
		t.Fatalf("Msgs(nil) = %#v, want empty", got)
	}
	if got := Msgs(func() tea.Msg { return nil }); len(got) != 0 {
		t.Fatalf("Msgs(nil-returning cmd) = %#v, want empty", got)
	}

	single := func(v string) tea.Cmd { return func() tea.Msg { return v } }
	cmd := tea.Sequence(
		single("first"),
		nil,
		tea.Batch(
			single("second"),
			func() tea.Msg { return nil },
			tea.Sequence(single("third"), single("fourth")),
		),
	)
	got := Msgs(cmd)
	want := []tea.Msg{"first", "second", "third", "fourth"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Msgs = %#v, want %#v", got, want)
	}
}

func TestForWidthsRunsEachWidth(t *testing.T) {
	var seen []int
	ForWidths(t, []int{80, 118, 200}, func(_ *testing.T, w int) {
		seen = append(seen, w)
	})
	want := []int{80, 118, 200}
	if !reflect.DeepEqual(seen, want) {
		t.Fatalf("seen widths = %v, want %v", seen, want)
	}
}

func TestKeyBuildsExpectedMessages(t *testing.T) {
	cases := []struct {
		in       string
		wantType tea.KeyType
		wantStr  string
	}{
		{in: "enter", wantType: tea.KeyEnter, wantStr: "enter"},
		{in: "esc", wantType: tea.KeyEsc, wantStr: "esc"},
		{in: "tab", wantType: tea.KeyTab, wantStr: "tab"},
		{in: "shift+tab", wantType: tea.KeyShiftTab, wantStr: "shift+tab"},
		{in: "backspace", wantType: tea.KeyBackspace, wantStr: "backspace"},
		{in: "delete", wantType: tea.KeyDelete, wantStr: "delete"},
		{in: "space", wantType: tea.KeySpace, wantStr: " "},
		{in: " ", wantType: tea.KeySpace, wantStr: " "},
		{in: "up", wantType: tea.KeyUp, wantStr: "up"},
		{in: "down", wantType: tea.KeyDown, wantStr: "down"},
		{in: "left", wantType: tea.KeyLeft, wantStr: "left"},
		{in: "right", wantType: tea.KeyRight, wantStr: "right"},
		{in: "home", wantType: tea.KeyHome, wantStr: "home"},
		{in: "end", wantType: tea.KeyEnd, wantStr: "end"},
		{in: "pgup", wantType: tea.KeyPgUp, wantStr: "pgup"},
		{in: "pgdown", wantType: tea.KeyPgDown, wantStr: "pgdown"},
		{in: "pgdn", wantType: tea.KeyPgDown, wantStr: "pgdown"},
		{in: "ctrl+a", wantType: tea.KeyCtrlA, wantStr: "ctrl+a"},
		{in: "ctrl+c", wantType: tea.KeyCtrlC, wantStr: "ctrl+c"},
		{in: "ctrl+d", wantType: tea.KeyCtrlD, wantStr: "ctrl+d"},
		{in: "ctrl+f", wantType: tea.KeyCtrlF, wantStr: "ctrl+f"},
		{in: "ctrl+s", wantType: tea.KeyCtrlS, wantStr: "ctrl+s"},
		{in: "ctrl+u", wantType: tea.KeyCtrlU, wantStr: "ctrl+u"},
		{in: "j", wantType: tea.KeyRunes, wantStr: "j"},
		{in: "G", wantType: tea.KeyRunes, wantStr: "G"},
		{in: "abc", wantType: tea.KeyRunes, wantStr: "abc"},
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			got := Key(tc.in)
			if got.Type != tc.wantType || got.String() != tc.wantStr {
				t.Fatalf("Key(%q) = {Type:%v, String:%q}, want {Type:%v, String:%q}",
					tc.in, got.Type, got.String(), tc.wantType, tc.wantStr)
			}
		})
	}
}

func TestCheckScreenPasses(t *testing.T) {
	CheckScreen(t, func(w, h int) string {
		return strings.Repeat(strings.Repeat("x", w)+"\n", max(h-1, 0)) + strings.Repeat("y", w)
	})
}

func TestCheckScreenFindsWideFrame(t *testing.T) {
	errs := screenErrors(func(w, _ int) string { return strings.Repeat("x", w+1) })
	if len(errs) == 0 || !strings.Contains(errs[0], "width") {
		t.Fatalf("errs = %v, want a width error", errs)
	}
}

func TestCheckScreenFindsTallFrame(t *testing.T) {
	errs := screenErrors(func(_, h int) string { return strings.Repeat("\n", h) })
	if len(errs) == 0 || !strings.Contains(errs[0], "height") {
		t.Fatalf("errs = %v, want a height error", errs)
	}
}

func TestCheckScreenFindsCallOrder(t *testing.T) {
	n := 0
	errs := screenErrors(func(_, _ int) string { n++; return strings.Repeat("x", n%2) })
	if len(errs) == 0 {
		t.Fatal("call-order dependence not found")
	}
}

func TestHintsWidth(t *testing.T) {
	if got := HintsWidth(nil); got != 0 {
		t.Fatalf("empty = %d", got)
	}
	pairs := [][2]string{{"enter", "open"}, {"d", "download"}, {"é", "ü"}}
	// "enter open"(10) + 2 + "d download"(10) + 2 + "é ü"(3)
	if got := HintsWidth(pairs); got != 27 {
		t.Fatalf("got %d, want 27", got)
	}
}

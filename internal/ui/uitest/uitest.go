// Package uitest provides shared test helpers for terminal UI views.
package uitest

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

var update = flag.Bool("update", false, "rewrite golden files")

// Golden compares got against the golden file at path, rewriting the file first
// when the -update test flag is set.
func Golden(t *testing.T, path, got string) {
	t.Helper()
	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Fatalf("golden %s mismatch\n--- got\n%s\n--- want\n%s", path, got, want)
	}
}

func checkFits(out string, w, h int) []string {
	var errs []string
	lines := strings.Split(out, "\n")
	if h > 0 && len(lines) > h {
		errs = append(errs, fmt.Sprintf("height %d exceeds %d", len(lines), h))
	}
	for i, line := range lines {
		if lw := ansi.StringWidth(line); lw > w {
			errs = append(errs, fmt.Sprintf("line %d width %d exceeds %d: %q", i, lw, w, line))
		}
	}
	return errs
}

// AssertFits checks that rendered output stays within width w and, when h > 0,
// height h. Width is measured with ANSI escapes stripped.
func AssertFits(t *testing.T, out string, w, h int) {
	t.Helper()
	for _, msg := range checkFits(out, w, h) {
		t.Error(msg)
	}
}

// Strip removes ANSI escape sequences from s.
func Strip(s string) string {
	return ansi.Strip(s)
}

// cmdSlice returns the commands inside a batch or sequence message. Both are
// []tea.Cmd, but Bubble Tea keeps the sequence type unexported.
func cmdSlice(m tea.Msg) ([]tea.Cmd, bool) {
	if b, ok := m.(tea.BatchMsg); ok {
		return b, true
	}
	rv := reflect.ValueOf(m)
	if rv.Kind() != reflect.Slice || rv.Type().Elem() != reflect.TypeFor[tea.Cmd]() {
		return nil, false
	}
	cmds, ok := rv.Convert(reflect.TypeFor[[]tea.Cmd]()).Interface().([]tea.Cmd)
	return cmds, ok
}

// Msgs executes cmd and recursively unpacks batch and sequence messages.
// Nil commands and nil messages are ignored.
func Msgs(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	msg := cmd()
	if msg == nil {
		return nil
	}
	if list, ok := cmdSlice(msg); ok {
		var out []tea.Msg
		for _, c := range list {
			out = append(out, Msgs(c)...)
		}
		return out
	}
	return []tea.Msg{msg}
}

// ForWidths runs fn in a subtest for each terminal width in widths.
func ForWidths(t *testing.T, widths []int, fn func(t *testing.T, w int)) {
	t.Helper()
	for _, w := range widths {
		t.Run(fmt.Sprintf("%d", w), func(t *testing.T) {
			fn(t, w)
		})
	}
}

// Key builds a Bubble Tea key message from a key name (such as "enter", "esc",
// "shift+tab", "ctrl+s", "space", "pgdown") or rune text.
func Key(s string) tea.KeyMsg {
	switch s {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "tab":
		return tea.KeyMsg{Type: tea.KeyTab}
	case "shift+tab":
		return tea.KeyMsg{Type: tea.KeyShiftTab}
	case "backspace":
		return tea.KeyMsg{Type: tea.KeyBackspace}
	case "delete":
		return tea.KeyMsg{Type: tea.KeyDelete}
	case "space", " ":
		return tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}
	case "up":
		return tea.KeyMsg{Type: tea.KeyUp}
	case "down":
		return tea.KeyMsg{Type: tea.KeyDown}
	case "left":
		return tea.KeyMsg{Type: tea.KeyLeft}
	case "right":
		return tea.KeyMsg{Type: tea.KeyRight}
	case "home":
		return tea.KeyMsg{Type: tea.KeyHome}
	case "end":
		return tea.KeyMsg{Type: tea.KeyEnd}
	case "pgup":
		return tea.KeyMsg{Type: tea.KeyPgUp}
	case "pgdown", "pgdn":
		return tea.KeyMsg{Type: tea.KeyPgDown}
	}
	if len(s) == 6 && strings.HasPrefix(s, "ctrl+") && s[5] >= 'a' && s[5] <= 'z' {
		return tea.KeyMsg{Type: tea.KeyType(s[5] - 'a' + 1)}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

var (
	screenWidths  = []int{1, 2, 3, 40, 80, 118, 200}
	screenHeights = []int{1, 3, 15, 36}
)

// screenErrors renders view at every size, then again in reverse order, and
// returns every problem found.
func screenErrors(view func(width, height int) string) []string {
	var errs []string
	first := map[[2]int]string{}
	for _, w := range screenWidths {
		for _, h := range screenHeights {
			out := view(w, h)
			first[[2]int{w, h}] = out
			for _, e := range checkFits(out, w, h) {
				errs = append(errs, fmt.Sprintf("%dx%d: %s", w, h, e))
			}
		}
	}
	for i := len(screenWidths) - 1; i >= 0; i-- {
		for j := len(screenHeights) - 1; j >= 0; j-- {
			w, h := screenWidths[i], screenHeights[j]
			if view(w, h) != first[[2]int{w, h}] {
				errs = append(errs, fmt.Sprintf("%dx%d: output depends on call order", w, h))
			}
		}
	}
	return errs
}

// CheckScreen runs view at widths 1,2,3,40,80,118,200 and heights 1,3,15,36
// and asserts that every frame fits; view must not depend on call order.
func CheckScreen(t *testing.T, view func(width, height int) string) {
	t.Helper()
	for _, e := range screenErrors(view) {
		t.Error(e)
	}
}

// HintsWidth is the width in cells of the hints line "k label  k label".
func HintsWidth(pairs [][2]string) int {
	n := 0
	for i, p := range pairs {
		if i > 0 {
			n += 2
		}
		n += ansi.StringWidth(p[0]) + 1 + ansi.StringWidth(p[1])
	}
	return n
}

// HostilePaste is a bracketed paste that carries an OSC 52 clipboard write
// ended by BEL, a C1 CSI, a CR and a tab, around plain letters.
const HostilePaste = "a\x1b]52;c;ZXZpbA==\x07b\u009b31mc\rd\te"

// Paste builds the key message Bubble Tea sends for a bracketed paste of s.
func Paste(s string) tea.KeyMsg {
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s), Paste: true}
}

// Dirty reports whether raw frame text still holds something a terminal would
// act on: an OSC or any ESC that is not a CSI colour sequence, BEL, CR or a C1
// control character. Pass the output of View before it is stripped.
func Dirty(frame string) bool {
	for i, r := range frame {
		switch {
		case r == '\a', r == '\r', r >= 0x80 && r <= 0x9f:
			return true
		case r == 0x1b && !strings.HasPrefix(frame[i:], "\x1b["):
			return true
		}
	}
	return false
}

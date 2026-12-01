package joblog

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

// These tests use only Update and View so they hold for any implementation
// that keeps the cursor inside the rendered window.

func resize(v *View, w, h int) *View {
	nv, _ := v.Update(ui.ResizeMsg{Width: w, Height: h})
	return nv.(*View)
}

// cursorText renders like the shell does (View at the resize size) and returns
// the text of the row carrying the cursor mark, or "" when none is shown.
func cursorText(t *testing.T, v *View, w, h int) string {
	t.Helper()
	out := v.View(w, h)
	lines := strings.Split(out, "\n")
	if len(lines) > h {
		t.Fatalf("frame has %d rows for height %d", len(lines), h)
	}
	for i, l := range lines {
		if got := ansi.StringWidth(l); got > w {
			t.Fatalf("row %d is %d wide for width %d: %q", i, got, w, l)
		}
	}
	for _, l := range lines {
		if s := uitest.Strip(l); strings.HasPrefix(s, "▌") {
			return strings.TrimSpace(strings.TrimLeft(strings.TrimPrefix(s, "▌"), " 0123456789"))
		}
	}
	return ""
}

func wantCursor(t *testing.T, step string, v *View, w, h int, want string) {
	t.Helper()
	if got := cursorText(t, v, w, h); got != want {
		t.Fatalf("%s: cursor row %q, want %q", step, got, want)
	}
}

func TestLogScrollResizeWhileFollowing(t *testing.T) {
	v := feed(newView(), fixedState, manyLines(200))
	wantCursor(t, "follow", v, 104, 12, "line 199")
	for _, sz := range [][2]int{{104, 5}, {80, 30}, {20, 6}, {104, 12}} {
		v = resize(v, sz[0], sz[1])
		wantCursor(t, fmt.Sprintf("resize %v", sz), v, sz[0], sz[1], "line 199")
	}
	v = press(v, "k", "k", "k")
	wantCursor(t, "scroll up", v, 104, 12, "line 196")
	if v.follow {
		t.Fatal("scrolling up must stop follow")
	}
	// Shrink while scrolled up: the cursor stays visible.
	v = resize(v, 80, 5)
	wantCursor(t, "shrink scrolled", v, 80, 5, "line 196")
}

func TestLogScrollGotoTopBottom(t *testing.T) {
	v := feed(newView(), fixedState, manyLines(200))
	v = press(v, "g")
	wantCursor(t, "g", v, 104, 12, "line 0")
	v = press(v, "G")
	wantCursor(t, "G", v, 104, 12, "line 199")
	if !v.follow {
		t.Fatal("G must follow")
	}
	v = press(v, "ctrl+u")
	wantCursor(t, "ctrl+u", v, 104, 12, "line 195")
	v = press(v, "ctrl+d", "ctrl+d")
	wantCursor(t, "ctrl+d", v, 104, 12, "line 199")
}

func TestLogScrollSearchOffscreen(t *testing.T) {
	v := feed(newView(), fixedState, manyLines(200))
	v = press(v, "g", "/", "l", "i", "n", "e", " ", "1", "7", "enter")
	wantCursor(t, "enter", v, 104, 12, "line 17")
	v = press(v, "n")
	wantCursor(t, "n", v, 104, 12, "line 170")
	v = press(v, "n", "n", "n", "n", "n", "n", "n", "n", "n")
	wantCursor(t, "n x9", v, 104, 12, "line 179")
	v = press(v, "n") // wraps to the first hit
	wantCursor(t, "n wrap", v, 104, 12, "line 17")
	v = press(v, "N") // wraps back to the last hit
	wantCursor(t, "N wrap", v, 104, 12, "line 179")
	if v.follow {
		t.Fatal("N backwards must stop follow")
	}
	// The search line takes a body row; the cursor must still be visible.
	v = resize(v, 104, 6)
	wantCursor(t, "tiny with search", v, 104, 6, "line 179")
}

func TestLogScrollSectionJump(t *testing.T) {
	v := feed(newView(), fixedState, gitlabLog+manyLines(100))
	v = press(v, "g", "]", "]")
	got := cursorText(t, v, 104, 12)
	if got == "" || strings.HasPrefix(got, "line ") {
		t.Fatalf("] must land on a section header in view, got %q", got)
	}
	v = press(v, "G", "[")
	if cursorText(t, v, 104, 12) == "" {
		t.Fatal("[ from the bottom left the cursor off screen")
	}
}

func TestLogScrollSelectionExtendsPastBottom(t *testing.T) {
	clip := &fakeClip{}
	v := viewWith(clip)
	v = resize(v, 104, 8) // body of 5 rows
	v = feed(v, fixedState, manyLines(30))
	v = press(v, "g", "v")
	for range 12 {
		v = press(v, "j")
	}
	wantCursor(t, "extend", v, 104, 8, "line 12")
	v, _ = pressYank(v)
	if len(clip.got) != 1 || clip.got[0] != "line 0\nline 1\nline 2\nline 3\nline 4\nline 5\nline 6\nline 7\nline 8\nline 9\nline 10\nline 11\nline 12" {
		t.Fatalf("copied %q", clip.got)
	}
	// Selection upward past the top of the window.
	v = press(v, "G", "v")
	for range 12 {
		v = press(v, "k")
	}
	wantCursor(t, "extend up", v, 104, 8, "line 17")
	_, _ = pressYank(v)
	if len(clip.got) != 2 || !strings.HasPrefix(clip.got[1], "line 17\n") || !strings.HasSuffix(clip.got[1], "line 29") {
		t.Fatalf("copied %q", clip.got)
	}
}

func TestLogScrollTraceWhileScrolledUp(t *testing.T) {
	v := feed(newView(), fixedState, manyLines(100))
	v = press(v, "k", "k", "k", "k", "k")
	if v.follow {
		t.Fatal("follow must be off")
	}
	wantCursor(t, "before", v, 104, 12, "line 94")
	v = feed(v, fixedState, "extra 1\nextra 2\n"+manyLines(50))
	wantCursor(t, "after append", v, 104, 12, "line 94")
	// f resumes following.
	v = press(v, "f")
	if got := cursorText(t, v, 104, 12); got != "line 49" {
		t.Fatalf("follow resumed at %q", got)
	}
	v = feed(v, fixedState, "tail\n")
	wantCursor(t, "follow append", v, 104, 12, "tail")
}

func assertFits(t *testing.T, v *View, w, h int, tag string) {
	t.Helper()
	rows := strings.Split(v.View(w, h), "\n")
	if len(rows) > h {
		t.Fatalf("%s: %d rows", tag, len(rows))
	}
	for _, r := range rows {
		if ansi.StringWidth(r) > w {
			t.Fatalf("%s: row too wide %q", tag, r)
		}
	}
}

func assertCursorInWindow(t *testing.T, v *View, w, h int, tag string) {
	t.Helper()
	if v.cursor < 0 || v.top < 0 || v.cursor >= max(v.rows(), 1) {
		t.Fatalf("%s: cursor %d top %d rows %d", tag, v.cursor, v.top, v.rows())
	}
	if v.bodyHeight(h) >= 1 && v.rows() > 0 && w >= 6 && cursorText(t, v, w, h) == "" {
		t.Fatalf("%s: cursor not visible", tag)
	}
}

func TestLogScrollTinySizes(t *testing.T) {
	keySets := [][]string{nil, {"g"}, {"j", "j"}, {"G"}, {"/", "1", "enter", "n"}, {"]", "["}, {"z"}, {"v", "k", "y"}}
	for _, w := range []int{1, 2, 20, 80} {
		for h := 1; h <= 6; h++ {
			for _, keys := range keySets {
				t.Run(fmt.Sprintf("w%d_h%d_%v", w, h, keys), func(t *testing.T) {
					v := feed(newView(), fixedState, gitlabLog+manyLines(40))
					v = press(resize(v, w, h), keys...)
					tag := fmt.Sprintf("w%d h%d %v", w, h, keys)
					assertFits(t, v, w, h, tag)
					assertCursorInWindow(t, v, w, h, tag)
				})
			}
		}
	}
}

// Update, not View, owns the window: after every message the cursor row is
// inside [top, top+body) for the last ResizeMsg size.
func TestLogScrollWindowKeptByUpdate(t *testing.T) {
	v := feed(newView(), fixedState, manyLines(200))
	check := func(step string) {
		t.Helper()
		body := v.bodyHeight(v.height)
		if body > 0 && (v.cursor < v.top || v.cursor >= v.top+body) {
			t.Fatalf("%s: cursor %d outside window [%d,%d)", step, v.cursor, v.top, v.top+body)
		}
	}
	check("follow")
	v = resize(v, 40, 6)
	check("resize small")
	v = press(v, "k", "k", "k", "k", "k", "k", "k")
	check("scroll up")
	v = resize(v, 120, 40)
	check("resize big")
	v = press(v, "g")
	check("g")
	v = press(v, "/", "1", "9", "9", "enter")
	check("search")
	v = resize(v, 40, 5)
	check("resize with search line")
	v = feed(v, fixedState, "more\n")
	check("append")
}

package listview_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/ui/components/listview"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/table"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

func TestSearchKey(t *testing.T) {
	var s listview.Search
	s.Start()
	if !s.Active() {
		t.Fatal("not active after Start")
	}
	for _, k := range []string{"m", "a", "x"} {
		if got := s.Key(uitest.Key(k)); got != listview.Edited {
			t.Fatalf("%q: %v", k, got)
		}
	}
	if s.Key(uitest.Key("backspace")) != listview.Edited || s.Query() != "ma" {
		t.Fatalf("query = %q", s.Query())
	}
	if s.Key(uitest.Key("space")) != listview.Edited || s.Query() != "ma " {
		t.Fatalf("query = %q", s.Query())
	}
	if s.Key(uitest.Key("down")) != listview.Down || s.Key(uitest.Key("up")) != listview.Up {
		t.Fatal("up/down not reported")
	}
	if s.Key(uitest.Key("tab")) != listview.None {
		t.Fatal("tab should be None")
	}
	if s.Key(uitest.Key("enter")) != listview.Applied || s.Active() || s.Query() != "ma " {
		t.Fatal("enter keeps the query and closes the box")
	}
	s.Start()
	if s.Key(uitest.Key("esc")) != listview.Cleared || s.Active() || s.Query() != "" {
		t.Fatal("esc clears the query and closes the box")
	}
}

func TestSearchBackspaceEmpty(t *testing.T) {
	var s listview.Search
	s.Key(uitest.Key("backspace"))
	if s.Query() != "" {
		t.Fatalf("query = %q", s.Query())
	}
}

func TestSearchLineFits(t *testing.T) {
	var s listview.Search
	s.Start()
	s.Set("hello")
	uitest.ForWidths(t, []int{4, 10, 40}, func(t *testing.T, w int) {
		if got := ansi.StringWidth(s.Line(w)); got != w {
			t.Fatalf("width %d, want %d", got, w)
		}
	})
}

func TestCursorMove(t *testing.T) {
	c := listview.Cursor{}
	steps := []struct {
		key  string
		want int
	}{
		{"j", 1},
		{"down", 2},
		{"j", 3},
		{"j", 4},
		{"j", 4}, // clamped at n-1
		{"k", 3},
		{"up", 2},
		{"g", 0},
		{"k", 0},
		{"G", 4},
		{"home", 0},
		{"end", 4},
		{"pgup", 1},
		{"pgdown", 4},
	}
	for _, s := range steps {
		if !c.Move(s.key, 5, 3) || c.Sel != s.want {
			t.Fatalf("%s: sel = %d, want %d", s.key, c.Sel, s.want)
		}
	}
	if c.Move("x", 5, 3) || c.Sel != 4 {
		t.Fatal("unknown key must not move")
	}
	var noPage listview.Cursor
	if noPage.Move("pgdown", 5, 0) {
		t.Fatal("pgdown without Page must be ignored")
	}
}

func TestCursorMoveEmpty(t *testing.T) {
	var c listview.Cursor
	c.Move("j", 0, 0)
	c.Move("G", 0, 0)
	if c.Sel != 0 {
		t.Fatalf("sel = %d", c.Sel)
	}
}

func TestCursorClamp(t *testing.T) {
	for _, tc := range []struct{ sel, n, want int }{{5, 3, 2}, {1, 3, 1}, {2, 0, 0}, {-1, 3, 0}} {
		c := listview.Cursor{Sel: tc.sel}
		c.Clamp(tc.n)
		if c.Sel != tc.want {
			t.Errorf("Clamp(%d) from %d = %d, want %d", tc.n, tc.sel, c.Sel, tc.want)
		}
	}
}

func TestCursorWindow(t *testing.T) {
	for _, tc := range []struct{ sel, rows, n, off, end int }{
		{0, 5, 20, 0, 5},
		{4, 5, 20, 0, 5},
		{5, 5, 20, 1, 6},
		{19, 5, 20, 15, 20},
		{2, 5, 3, 0, 3},
		{0, 0, 3, 1, 1}, // no rows: empty range
	} {
		c := listview.Cursor{Sel: tc.sel}
		off, end := c.Window(tc.rows, tc.n)
		if off != tc.off || end != tc.end {
			t.Errorf("sel %d rows %d n %d: %d..%d, want %d..%d", tc.sel, tc.rows, tc.n, off, end, tc.off, tc.end)
		}
	}
}

func spec(n int) listview.Spec {
	return listview.Spec{
		Loaded: true, What: "things", Empty: "no things", NoMatch: "no things match", Total: n, N: n, Rows: 4,
		Row: func(i int, sel bool) string { return fmt.Sprintf("row %d %v", i, sel) },
	}
}

func TestBodyRows(t *testing.T) {
	s := spec(10)
	s.Sel = 6
	got := listview.Body(s, 20)
	if len(got) != 4 {
		t.Fatalf("lines = %d", len(got))
	}
	if strings.TrimSpace(got[0]) != "row 3 false" || strings.TrimSpace(got[3]) != "row 6 true" {
		t.Fatalf("window wrong: %q", got)
	}
	uitest.AssertFits(t, strings.Join(got, "\n"), 20, 4)
}

func TestBodyStates(t *testing.T) {
	long := strings.Repeat("x", 50)
	errText := func(error) string { return "boom" }
	tests := []struct {
		name string
		mut  func(*listview.Spec)
		want string
	}{
		{"loading", func(s *listview.Spec) { s.Loaded = false }, "loading…"},
		{"error", func(s *listview.Spec) { s.Loaded, s.Err, s.ErrText = false, errors.New("x"), errText }, "could not load things: boom"},
		{"error default text", func(s *listview.Spec) { s.Loaded, s.Err = false, errors.New("raw") }, "could not load things: raw"},
		{"empty", func(s *listview.Spec) { s.N, s.Total = 0, 0 }, "no things"},
		{"no match", func(s *listview.Spec) { s.N = 0 }, "no things match"},
		{"empty truncated", func(s *listview.Spec) { s.N, s.Total, s.Empty = 0, 0, long }, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := spec(3)
			tc.mut(&s)
			got := listview.Body(s, 30)
			if len(got) != s.Rows {
				t.Fatalf("lines = %d, want %d", len(got), s.Rows)
			}
			uitest.AssertFits(t, strings.Join(got, "\n"), 30, s.Rows)
			if tc.want != "" && uitest.Strip(got[0]) != tc.want {
				t.Fatalf("first line %q, want %q", uitest.Strip(got[0]), tc.want)
			}
		})
	}
}

func TestRowStyle(t *testing.T) {
	bg, marker := listview.RowStyle(true)
	if marker != "▌ " {
		t.Fatalf("marker = %q", marker)
	}
	bg0, marker0 := listview.RowStyle(false)
	if marker0 != "  " || ansi.StringWidth(marker) != listview.MarkerWidth {
		t.Fatalf("marker0 = %q", marker0)
	}
	if got := bg(lipgloss.NewStyle()).GetBackground(); got == (lipgloss.NoColor{}) {
		t.Fatal("selected style has no background")
	}
	if got := bg0(lipgloss.NewStyle()).GetBackground(); got != (lipgloss.NoColor{}) {
		t.Fatalf("unselected background = %v", got)
	}
}

func TestCursorMoveOutOfRange(t *testing.T) {
	c := listview.Cursor{Sel: 9}
	c.Move("j", 3, 0)
	if c.Sel != 2 {
		t.Fatalf("sel = %d, want 2", c.Sel)
	}
}

func TestHeader(t *testing.T) {
	cols := []table.Column{{Title: "AAA", Min: 5}, {Title: "BBB", Min: 5}}
	layout := table.Compute(cols, 30, 1)
	got := uitest.Strip(listview.Header(layout, cols, 30))
	if !strings.HasPrefix(got, "  AAA") || !strings.Contains(got, "BBB") {
		t.Fatalf("header = %q", got)
	}
	uitest.AssertFits(t, listview.Header(layout, cols, 8), 8, 1)
}

func TestBodySanitizesHostileRows(t *testing.T) {
	tests := []struct {
		name      string
		raw       string
		wantPlain string
		wantSGR   string
	}{
		{
			name:      "bidi override",
			raw:       "ok\u202eevil",
			wantPlain: "okevil",
		},
		{
			name:      "nul byte",
			raw:       "ab\x00cd",
			wantPlain: "abcd",
		},
		{
			name:      "crlf newline",
			raw:       "line1\r\nline2",
			wantPlain: "line1line2",
		},
		{
			name:      "osc52 clipboard escape",
			raw:       "hi\x1b]52;c;aGk=\x07there",
			wantPlain: "hithere",
		},
		{
			name:      "sgr colour kept alongside hostile escapes",
			raw:       "\x1b[31mred\x1b[0m\u202e\x00\r\n\x1b]52;c;aGk=\x07!",
			wantPlain: "red!",
			wantSGR:   "\x1b[31m",
		},
		{
			name:      "unclosed sgr sequence is reset",
			raw:       "\x1b[41malert",
			wantPlain: "alert",
			wantSGR:   "\x1b[41m",
		},
	}
	const width = 20
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := spec(1)
			s.Row = func(int, bool) string { return tc.raw }
			body := listview.Body(s, width)
			assertSanitizedRow(t, body, s.Rows, width, tc.wantPlain, tc.wantSGR)
		})
	}
}

func assertSanitizedRow(t *testing.T, body []string, rows, width int, wantPlain, wantSGR string) {
	t.Helper()
	if len(body) != rows {
		t.Fatalf("lines = %d, want %d", len(body), rows)
	}
	uitest.AssertFits(t, strings.Join(body, "\n"), width, rows)
	line := body[0]
	assertNoHostile(t, line)
	if wantSGR != "" {
		if !strings.Contains(line, wantSGR) {
			t.Fatalf("SGR colour %q lost in %q", wantSGR, line)
		}
		if !strings.HasSuffix(line, ansi.ResetStyle) {
			t.Fatalf("styled row not terminated with reset: %q", line)
		}
	}
	if got := strings.TrimSpace(uitest.Strip(line)); got != wantPlain {
		t.Fatalf("plain = %q, want %q", got, wantPlain)
	}
}

func assertNoHostile(t *testing.T, s string) {
	t.Helper()
	if strings.ContainsAny(s, "\u202e\x00\r\n\x07") || strings.Contains(s, "\x1b]") {
		t.Fatalf("hostile sequence survived: %q", s)
	}
}

func TestSearchAndBodyStatesSanitizeHostileText(t *testing.T) {
	hostile := "ok\u202e\x00\r\n\x1b]52;c;aGk=\x07end"

	var sr listview.Search
	sr.Start()
	sr.Set(hostile)
	line := sr.Line(40)
	uitest.AssertFits(t, line, 40, 1)
	assertNoHostile(t, line)

	cases := []struct {
		name string
		mut  func(*listview.Spec)
	}{
		{"error", func(s *listview.Spec) { s.Loaded, s.Err, s.What = false, errors.New(hostile), hostile }},
		{"empty", func(s *listview.Spec) { s.N, s.Total, s.Empty = 0, 0, hostile }},
		{"no match", func(s *listview.Spec) { s.N, s.NoMatch = 0, hostile }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := spec(3)
			tc.mut(&s)
			body := listview.Body(s, 40)
			if len(body) != s.Rows {
				t.Fatalf("lines = %d, want %d", len(body), s.Rows)
			}
			uitest.AssertFits(t, strings.Join(body, "\n"), 40, s.Rows)
			assertNoHostile(t, body[0])
		})
	}
}

func TestHeaderAndBodyNarrowWidths(t *testing.T) {
	cols := []table.Column{{Title: "AAA", Min: 5}, {Title: "BBB", Min: 5}}
	if got := listview.Header(table.Compute(cols, 0, 1), cols, 0); got != "" {
		t.Fatalf("Header at width 0 = %q, want empty", got)
	}
	uitest.ForWidths(t, []int{1, 2, 3}, func(t *testing.T, w int) {
		layout := table.Compute(cols, max(w-listview.MarkerWidth, 0), 1)
		h := listview.Header(layout, cols, w)
		uitest.AssertFits(t, h, w, 1)
		if w >= 2 && !strings.HasPrefix(uitest.Strip(h), "  ") {
			t.Fatalf("width %d header = %q, want 2-space marker pad", w, uitest.Strip(h))
		}
		s := spec(2)
		uitest.AssertFits(t, strings.Join(listview.Body(s, w), "\n"), w, s.Rows)
		s.Loaded = false
		uitest.AssertFits(t, strings.Join(listview.Body(s, w), "\n"), w, s.Rows)
	})
}

func TestMarker(t *testing.T) {
	if got := listview.Marker(false); got != "  " {
		t.Errorf("unselected = %q", got)
	}
	if got := uitest.Strip(listview.Marker(true)); got != "▌ " {
		t.Errorf("selected = %q", got)
	}
}

func TestSearchDropsPastedControls(t *testing.T) {
	var s listview.Search
	s.Start()
	s.Key(uitest.Paste(uitest.HostilePaste))
	if got := s.Query(); got != "abc d e" {
		t.Fatalf("query = %q", got)
	}
}

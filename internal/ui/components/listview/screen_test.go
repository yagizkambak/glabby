package listview_test

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/ui/components/listview"
	"gitlab.com/yagizkambak/glabby/internal/ui/components/table"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

func testScreen(n int) listview.Screen {
	return listview.Screen{
		Filter: "filter", State: "empty state", N: n, Total: 214, Sel: 1, Noun: "things", Gap: 1,
		Cols:     []table.Column{{Title: "NAME", Min: 8, Flex: 1}},
		BoxLines: 4,
		Box:      func(_ int) []string { return []string{"box1", "box2", "box3", "box4"} },
	}
}

func TestScreenRender(t *testing.T) {
	s := testScreen(3)
	s.Row = func(i int, sel bool, _ table.Layout) string { return listview.Marker(sel) + "row" + strconv.Itoa(i) }
	lines := strings.Split(uitest.Strip(s.Render(40, 12)), "\n")
	if len(lines) != 12 || lines[0] != "filter" || !strings.HasPrefix(lines[1], "  NAME") {
		t.Fatalf("layout:\n%s", strings.Join(lines, "\n"))
	}
	if strings.TrimSpace(lines[3]) != "▌ row1" || !strings.Contains(lines[7], " 3 of 214 things") || lines[8] != "box1" {
		t.Errorf("rows, count line or box misplaced:\n%s", strings.Join(lines, "\n"))
	}
	// Too short for the box: rows win.
	if out := uitest.Strip(s.Render(40, 6)); strings.Contains(out, "box1") || len(strings.Split(out, "\n")) != 6 {
		t.Errorf("box must go first:\n%s", out)
	}
	if out := s.Render(0, 5); out != "" {
		t.Errorf("no width = %q", out)
	}
}

func TestScreenStateWhenEmpty(t *testing.T) {
	out := uitest.Strip(testScreen(0).Render(40, 12))
	if out != "filter\nempty state" {
		t.Errorf("empty = %q", out)
	}
	if out := uitest.Strip(testScreen(0).Render(40, 1)); out != "filter" {
		t.Errorf("one line = %q", out)
	}
}

func TestPagerState(t *testing.T) {
	e := listview.Empty{Loading: "loading things…", Project: "no things in this project", Group: "no things in this group", NoMatch: "no things match %q"}
	errText := func(err error) string { return err.Error() }
	var p listview.Pager[int]
	state := func(group bool, q string) string { return uitest.Strip(p.State(60, e, group, q, errText)) }
	if got := state(false, ""); got != "loading things…" {
		t.Errorf("loading = %q", got)
	}
	p.Apply(p.Reset(), page("", 0), nil, t0)
	for _, c := range []struct {
		group bool
		q     string
		want  string
	}{{false, "", e.Project}, {true, "", e.Group}, {false, "ui\x1b[2J", `no things match "ui"`}} {
		if got := state(c.group, c.q); got != c.want {
			t.Errorf("state(%v, %q) = %q, want %q", c.group, c.q, got, c.want)
		}
	}
	p.Apply(p.Reset(), page("", 0), errors.New("boom"), t0)
	if got := state(false, "ui"); got != "⚠ boom" {
		t.Errorf("error wins over the query: %q", got)
	}
	if got := uitest.Strip(p.State(4, e, false, "", errText)); got != "⚠ b…" {
		t.Errorf("truncated = %q", got)
	}
}

func TestPagerSummary(t *testing.T) {
	var p listview.Pager[int]
	sum := func(total, width int) string {
		return uitest.Strip(p.Summary("things", total, t0.Add(8*time.Second), 0, width))
	}
	if got := sum(0, 40); !strings.HasSuffix(got, "loading") {
		t.Errorf("loading = %q", got)
	}
	p.Apply(p.Reset(), page("", 214, 1), nil, t0)
	if got := sum(p.Total, 40); got != "214 things · loaded 8s ago" {
		t.Errorf("loaded = %q", got)
	}
	if got := sum(7, 40); got != "7 things · loaded 8s ago" {
		t.Errorf("override total = %q", got)
	}
	if got := sum(p.Total, 10); len([]rune(got)) > 10 {
		t.Errorf("not cut to width: %q", got)
	}
	p.Apply(p.Reset(), page("", 0), errors.New("boom"), t0)
	if got := sum(p.Total, 40); got != "214 things · stale" {
		t.Errorf("stale = %q", got)
	}
	var failed listview.Pager[int]
	failed.Apply(failed.Reset(), page("", 0), errors.New("boom"), t0)
	if got := uitest.Strip(failed.Summary("things", 0, t0, 0, 40)); got != "" {
		t.Errorf("first failure = %q", got)
	}
}

func TestScreenCountWithoutTotal(t *testing.T) {
	s := testScreen(3)
	s.Row = func(i int, sel bool, _ table.Layout) string { return listview.Marker(sel) + "row" + strconv.Itoa(i) }
	s.NoTotal = true
	if out := uitest.Strip(s.Render(40, 12)); !strings.Contains(out, "\n 3 things\n") {
		t.Errorf("no total:\n%s", out)
	}
	s.More = true
	if out := uitest.Strip(s.Render(40, 12)); !strings.Contains(out, "\n 3+ things\n") {
		t.Errorf("more pages:\n%s", out)
	}
}

func TestNoun(t *testing.T) {
	for _, c := range []struct {
		n         int
		in, wants string
	}{{0, "tags", "tags"}, {1, "tags", "tag"}, {2, "tags", "tags"}, {1, "repositories", "repository"}, {1, "packages", "package"}} {
		if got := listview.Noun(c.n, c.in); got != c.wants {
			t.Errorf("Noun(%d, %q) = %q, want %q", c.n, c.in, got, c.wants)
		}
	}
}

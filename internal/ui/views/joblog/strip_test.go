package joblog

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"gitlab.com/yagizkambak/glabby/internal/model"

	"gitlab.com/yagizkambak/glabby/internal/ui/textfmt"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

// sectionLog is n top-level sections s0..s<n-1>, each with one body line, then
// a tail line.
func manySections(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "\x1b[0Ksection_start:%d:s%d\r\x1b[0Kh%d\nbody %d\n\x1b[0Ksection_end:%d:s%d\r\x1b[0K\n", i, i, i, i, i+1, i)
	}
	b.WriteString("tail\n")
	return b.String()
}

func stripView(n int, st model.Status) *View {
	s := fixedState
	s.Status = st
	return feed(newView(), s, manySections(n))
}

// fullStrip is the section strip built from every top-level section, the way
// it was drawn before only the window around the cursor was rendered.
func fullStrip(v *View, width int) string {
	lines := v.doc.Lines()
	li := v.lineAt(v.cursor)
	tops := v.idx.tops
	inside := -1
	for i, h := range tops {
		if h <= li && v.ownerOf(li) >= 0 {
			inside = i
		}
	}
	failed := scanFailed(v)
	var entries []string
	cur := 0
	for i, h := range tops {
		name, dur := shortName(lines[h]), ""
		if d := lines[h].Duration; d > 0 {
			dur = textfmt.Short(d)
		}
		switch {
		case i == inside:
			cur = i
			entries = append(entries, v.currentEntry(name, dur))
		case h < li:
			cur = i
			entries = append(entries, doneEntry(name, dur, i == failed))
		default:
			entries = append(entries, theme.Dim.Render("○ "+name))
		}
	}
	right := theme.Dim.Render("trace ") + kb(v.doc.Bytes()) + " " + theme.Info.Render(sparkline(v.deltas)) +
		" " + theme.Dim.Render("+"+kb(lastOr0(v.deltas)))
	avail := width - ansi.StringWidth(right) - 1
	if avail < minRightW {
		right, avail = "", width
	}
	left := fitStrip(entries, cur, avail)
	if right == "" {
		return ansi.Truncate(left, width, "")
	}
	return left + strings.Repeat(" ", max(width-ansi.StringWidth(left)-ansi.StringWidth(right), 1)) + right
}

// scanFailed finds the section a failed job broke in by scanning all of them.
func scanFailed(v *View) int {
	failed := -1
	if v.state.Status != model.StatusFailed {
		return failed
	}
	lines, tops := v.doc.Lines(), v.idx.tops
	for i, h := range tops {
		switch lines[h].Section {
		case "step_script":
			failed = i
		case "after_script", "upload_artifacts_on_failure", "cleanup_file_variables":
		default:
			if failed < 0 || lines[tops[failed]].Section != "step_script" {
				failed = i
			}
		}
	}
	return failed
}

func TestSectionStripWindowEqualsFullStrip(t *testing.T) {
	for _, st := range []model.Status{model.StatusRunning, model.StatusFailed} {
		v := stripView(400, st)
		for _, w := range []int{20, 40, 80, 118, 200} {
			for _, row := range []int{0, 1, 2, 3, 4, 5, 200, 599, 600, 601, 1000, 1199, 1200, v.rows() - 2, v.rows() - 1} {
				v.cursor = min(row, v.rows()-1)
				got, want := uitest.Strip(v.sectionStrip(w)), uitest.Strip(fullStrip(v, w))
				if got != want {
					t.Fatalf("%s w=%d row=%d\n got %q\nwant %q", st, w, row, got, want)
				}
			}
		}
	}
}

func TestSectionStripFrames(t *testing.T) {
	v := stripView(40, model.StatusRunning)
	cases := []struct {
		row  int
		want string
	}{
		{0, " ◐ s0 0:01  › ○ s1 › ○ s2 › ○ s3 › ○ s4 › ○ s5 › ○ s6 › ○ s7 › …       trace 2.6 KB        █ +2.6 KB"},
		{60, "… › ✓ s28 0:01 › ✓ s29 0:01 ›  ◐ s30 0:01  › ○ s31 › ○ s32 › ○ s33 › … trace 2.6 KB        █ +2.6 KB"},
		{119, "… › ✓ s35 0:01 › ✓ s36 0:01 › ✓ s37 0:01 › ✓ s38 0:01 › ✓ s39 0:01     trace 2.6 KB        █ +2.6 KB"},
	}
	for _, c := range cases {
		v.cursor = c.row
		if got := uitest.Strip(v.sectionStrip(100)); got != c.want {
			t.Errorf("row %d\n got %q\nwant %q", c.row, got, c.want)
		}
	}
}

// The work per frame is counted in allocations, so the test does not depend on
// the machine's speed.
func TestSectionStripCostIsFlat(t *testing.T) {
	cost := func(n int) float64 {
		v := stripView(n, model.StatusFailed)
		v.cursor = v.rows() / 2
		return testing.AllocsPerRun(20, func() { v.sectionStrip(118) })
	}
	small, big := cost(100), cost(100000)
	if big > 2*small {
		t.Fatalf("strip with 100k sections allocates %v times, with 100 %v", big, small)
	}
}

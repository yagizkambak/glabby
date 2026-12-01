package filedialog

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

func TestSpan(t *testing.T) {
	cases := map[time.Duration]string{
		3*24*time.Hour + time.Hour: "3 days", 25 * time.Hour: "1 day", 5*time.Hour + time.Minute: "5 hours",
		90 * time.Minute: "1 hour", 12 * time.Minute: "12 min", time.Second: "1 min",
	}
	for r, want := range cases {
		if got := span(r); got != want {
			t.Errorf("span(%v) = %q, want %q", r, got, want)
		}
	}
}

func TestExpiryNeverIsDash(t *testing.T) {
	arts := []model.Artifact{{Name: "a.zip", Type: "archive", Size: 1}}
	d := opened(t, newEnv(t, arts, nil))
	if !strings.Contains(uitest.Strip(d.View(100)), " -  ") {
		t.Fatalf("no dash:\n%s", d.View(100))
	}
}

func golden(t *testing.T, name string, w int) {
	t.Helper()
	d := opened(t, newEnv(t, sampleArts(), nil))
	uitest.Golden(t, filepath.Join("testdata", name+".golden"), uitest.Strip(d.View(w))+"\n")
}

func TestDialogGoldens(t *testing.T) {
	for _, w := range []int{118, 80, 40} {
		t.Run(fmt.Sprint(w), func(t *testing.T) { golden(t, fmt.Sprintf("list-%d", w), w) })
	}
}

func TestCancelGolden(t *testing.T) {
	e := newEnv(t, sampleArts(), nil)
	release := blocked(t, e, 70_000)
	defer release()
	d := &Dialog{}
	d.Open(e.deps, Artifacts(e.deps, target()))
	uitest.Golden(t, filepath.Join("testdata", "cancel-118.golden"), uitest.Strip(d.View(118))+"\n")
}

func TestDialogFitsNarrowWidths(t *testing.T) {
	uitest.ForWidths(t, []int{1, 2, 3}, func(t *testing.T, w int) {
		d := opened(t, newEnv(t, sampleArts(), nil))
		uitest.AssertFits(t, d.View(w), w, 30)
		e := newEnv(t, sampleArts(), nil)
		release := blocked(t, e, -1)
		defer release()
		c := &Dialog{}
		c.Open(e.deps, Artifacts(e.deps, target()))
		uitest.AssertFits(t, c.View(w), w, 30)
	})
}

func TestDialogShortTerminal(t *testing.T) {
	var arts []model.Artifact
	for i := range 40 {
		arts = append(arts, model.Artifact{Name: fmt.Sprintf("f%02d.zip", i), Type: "archive", Size: 1})
	}
	d := opened(t, newEnv(t, arts, nil))
	for range 39 {
		d.Key(uitest.Key("j"))
	}
	out := d.View(118)
	if n := strings.Count(out, "\n") + 1; n > maxRows+9 {
		t.Fatalf("%d lines", n)
	}
	uitest.AssertFits(t, out, 118, maxRows+9)
}

func TestExpiryFitsItsColumn(t *testing.T) {
	for _, r := range []time.Duration{time.Second, 59 * time.Minute, 23 * time.Hour, 9999 * 24 * time.Hour} {
		text, _, _ := Item{ExpireAt: epoch.Add(r)}.status(epoch)
		if w := len([]rune(text)); w > noteW {
			t.Errorf("%v: %q is %d wide, column is %d", r, text, w, noteW)
		}
	}
}

func TestDialogOtherThemeColours(t *testing.T) {
	prev, profile := theme.Current(), lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { _ = theme.Apply(prev); lipgloss.SetColorProfile(profile) })
	d := opened(t, newEnv(t, sampleArts(), nil))
	var outs []string
	for _, n := range theme.Names() {
		if err := theme.Apply(n); err != nil {
			t.Fatal(err)
		}
		out := d.View(100)
		if !strings.Contains(out, theme.Border.Render("│")) || !strings.Contains(out, theme.Info.Render("→")) {
			t.Fatalf("theme %s: border or arrow not drawn in the theme colours", n)
		}
		outs = append(outs, out)
	}
	if len(outs) > 1 && outs[0] == outs[1] {
		t.Fatal("themes render identically")
	}
}

func TestDialogHeightFitsMinimumTerminal(t *testing.T) {
	var arts []model.Artifact
	for i := range 1000 {
		arts = append(arts, model.Artifact{Name: fmt.Sprintf("f%d.zip", i), Type: "archive", Size: 1})
	}
	d := opened(t, newEnv(t, arts, nil))
	for range 500 {
		d.Key(uitest.Key("j"))
	}
	if n := strings.Count(d.View(80), "\n") + 1; n > 15 {
		t.Fatalf("%d lines, the 80x20 terminal has 15 body rows", n)
	}
}

func TestTitleKeepsIDAndStatus(t *testing.T) {
	for _, w := range []int{118, 80, 50, 40} {
		t.Run(fmt.Sprint(w), func(t *testing.T) {
			d := opened(t, newEnv(t, sampleArts(), nil))
			d.src.Lead = strings.Repeat("long-job-name-", 8)
			d.src.Status = model.Status("failed\x1b[2J")
			raw := d.View(w)
			first := strings.Split(uitest.Strip(raw), "\n")[1]
			if !strings.Contains(first, "#18455 ○ failed") || strings.Contains(raw, "\x1b") {
				t.Fatalf("id or status lost: %q", first)
			}
		})
	}
}

func TestCancelKeepsPercentage(t *testing.T) {
	arts := []model.Artifact{{Name: strings.Repeat("long-name-", 20) + ".zip", Type: "archive"}}
	e := newEnv(t, arts, nil)
	release := blocked(t, e, 70_000)
	defer release()
	d := &Dialog{}
	d.Open(e.deps, Artifacts(e.deps, target()))
	out := uitest.Strip(d.View(118))
	if !strings.Contains(out, "… · 50% of 68.4 KiB") {
		t.Fatalf("percentage cut:\n%s", out)
	}
	uitest.AssertFits(t, out, 52, 20)
}

func TestDialogHeaderCountsAHiddenTail(t *testing.T) {
	arts := make([]model.Artifact, 7)
	for i := range arts {
		arts[i] = model.Artifact{Name: "f" + strconv.Itoa(i) + ".zip", Type: "archive", Size: 1}
	}
	e := newEnv(t, arts, nil)
	d := opened(t, e)
	if out := uitest.Strip(d.View(100)); !strings.Contains(out, "FILE · 6 of 7") || strings.Contains(out, "f6.zip") {
		t.Fatalf("no count on a cut list:\n%s", out)
	}
	for range 6 {
		d.Key(uitest.Key("j"))
	}
	if out := uitest.Strip(d.View(100)); !strings.Contains(out, "f6.zip") || !strings.Contains(out, "FILE · 6 of 7") {
		t.Fatalf("j/k must reach the hidden file:\n%s", out)
	}
	e = newEnv(t, arts[:6], nil)
	if out := uitest.Strip(opened(t, e).View(100)); strings.Contains(out, " of ") {
		t.Fatalf("a list that fits shows a count:\n%s", out)
	}
}

package packages

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"gitlab.com/yagizkambak/glabby/internal/gitlab"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/theme"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

func TestPackagesRenders(t *testing.T) {
	for _, group := range []bool{false, true} {
		name := map[bool]string{false: "project", true: "group"}[group]
		uitest.ForWidths(t, []int{80, 118}, func(t *testing.T, w int) {
			h := newHarness(t, true)
			h.answer = answerByScope
			h.open()
			if group {
				h.Press("S")
				h.selectRow(1)
			} else {
				h.selectRow(0)
			}
			out := h.Screen(w, map[int]int{80: 19, 118: 25}[w])
			uitest.Golden(t, fmt.Sprintf("testdata/%s_%d.golden", name, w), out)
		})
	}
}

func TestPackagesScreenFits(t *testing.T) {
	h := newHarness(t, true)
	h.answer = answerByScope
	h.open()
	uitest.CheckScreen(t, h.v.View)
	h.Press("S")
	uitest.CheckScreen(t, h.v.View)
	h.v.list.Search.Start()
	uitest.CheckScreen(t, h.v.View)
}

func TestPackagesColumnDropOrder(t *testing.T) {
	h := newHarness(t, true)
	h.answer = answerByScope
	h.open()
	head := func(w int) string { return lines(h.Screen(w, 19))[1] }
	if got := head(118); !strings.Contains(got, "BY") || !strings.Contains(got, "REF") || !strings.Contains(got, "PIPELINE") {
		t.Errorf("118 columns lose a column: %q", got)
	}
	if got := head(80); strings.Contains(got, "BY") || strings.Contains(got, "REF") || strings.Contains(got, "PIPELINE") || !strings.Contains(got, "PUBLISHED") {
		t.Errorf("80 columns: BY, REF and PIPELINE go, PUBLISHED stays: %q", got)
	}
	h.Press("S")
	if got := head(80); !strings.Contains(got, "PROJECT") || strings.Contains(got, "BY") || strings.Contains(got, "PIPELINE") {
		t.Errorf("80 columns in a group keep PROJECT: %q", got)
	}
}

func answerWith(page model.Page[model.Package], err error) func(model.Scope, gitlab.ListPackagesOptions) (model.Page[model.Package], error) {
	return func(model.Scope, gitlab.ListPackagesOptions) (model.Page[model.Package], error) { return page, err }
}

func TestPackagesLoadingState(t *testing.T) {
	h := newHarness(t, true)
	out := h.Screen(72, 20)
	if !strings.Contains(out, "loading packages…") || strings.Contains(out, "TYPE") {
		t.Errorf("loading:\n%s", out)
	}
	if got := uitest.Strip(h.v.Summary(40)); got != "◐ loading" {
		t.Errorf("summary = %q", got)
	}
}

func TestPackagesEmptyState(t *testing.T) {
	h := newHarness(t, true)
	h.answer = answerWith(model.Page[model.Package]{}, nil)
	h.open()
	if out := h.Screen(72, 20); !strings.Contains(out, "no packages in this project") {
		t.Errorf("empty:\n%s", out)
	}
	if got := uitest.Strip(h.v.Summary(40)); got != "0 packages · loaded 0s ago" {
		t.Errorf("summary = %q", got)
	}
	h.v.list.Ask.Scope.Group = true
	if out := h.Screen(72, 20); !strings.Contains(out, "no packages in this group") {
		t.Errorf("empty group:\n%s", out)
	}
}

func TestPackagesNoMatchState(t *testing.T) {
	h := newHarness(t, true)
	h.answer = func(_ model.Scope, o gitlab.ListPackagesOptions) (model.Page[model.Package], error) {
		if o.Name != "" {
			return model.Page[model.Package]{}, nil
		}
		return projectPage(), nil
	}
	h.open()
	h.Press("/")
	h.Type("billing-v9")
	h.Press("enter")
	out := h.Screen(72, 20)
	if !strings.Contains(out, `no packages match "billing-v9"`) || !strings.Contains(lines(out)[0], "name billing-v9") {
		t.Errorf("no match:\n%s", out)
	}
}

func TestPackagesErrorState(t *testing.T) {
	h := newHarness(t, true)
	h.answer = answerWith(model.Page[model.Package]{}, errors.New("insufficient permissions"))
	h.open()
	if out := h.Screen(72, 20); !strings.Contains(out, "⚠ insufficient permissions") {
		t.Errorf("error:\n%s", out)
	}
	if got := h.v.Summary(40); got != "" {
		t.Errorf("never loaded: summary %q", got)
	}
}

func TestPackagesErrorKeepsRows(t *testing.T) {
	h := newHarness(t, true).open()
	h.answer = func(model.Scope, gitlab.ListPackagesOptions) (model.Page[model.Package], error) {
		return model.Page[model.Package]{}, errors.New("boom")
	}
	h.Press("r")
	out := h.Screen(118, 25)
	if !strings.Contains(out, "@shop/ui") || !strings.Contains(out, "⚠ boom") {
		t.Errorf("a failed reload must keep the rows and say why:\n%s", out)
	}
	if got := uitest.Strip(h.v.Summary(60)); got != "214 packages · stale" {
		t.Errorf("summary = %q", got)
	}
}

func TestPackagesAgeAdvances(t *testing.T) {
	h := newHarness(t, true).open()
	if got := uitest.Strip(h.v.Summary(60)); got != "214 packages · loaded 0s ago" {
		t.Fatalf("summary = %q", got)
	}
	h.now = h.now.Add(8 * time.Second)
	if got := uitest.Strip(h.v.Summary(60)); got != "214 packages · loaded 8s ago" {
		t.Errorf("summary after 8s = %q: the age must advance without a request", got)
	}
	if n := len(h.requests()); n != 1 {
		t.Errorf("requests = %d", n)
	}
}

func TestPackagesFilterLegend(t *testing.T) {
	h := newHarness(t, true).open()
	if first := lines(h.Screen(118, 25))[0]; !strings.Contains(first, "S scope  t type  / search") {
		t.Errorf("wide filter line has no key legend: %q", first)
	}
	if first := lines(h.Screen(100, 25))[0]; strings.Contains(first, "S scope") {
		t.Errorf("legend shown at 100 columns: %q", first)
	}
}

func TestPackagesNonDefaultTheme(t *testing.T) {
	t.Cleanup(func() { _ = theme.Apply("") })
	h := newHarness(t, true).open()
	before := h.Screen(118, 25)
	if err := theme.Apply(theme.Names()[len(theme.Names())-1]); err != nil {
		t.Fatal(err)
	}
	if after := h.Screen(118, 25); after != before {
		t.Errorf("a theme changes colours only:\n%s\n%s", before, after)
	}
	uitest.CheckScreen(t, h.v.View)
}

func TestReadOnly(t *testing.T) {
	h := newHarness(t, false).open()
	h.Press("y")
	if got := h.LastToast(); got != "copied install command" {
		t.Errorf("a read-only token must still copy: %q", got)
	}
	for _, k := range []string{"t", "S", "r"} {
		h.Press(k)
		if strings.Contains(h.LastToast(), "read-only") {
			t.Errorf("%s: %q", k, h.LastToast())
		}
	}
}

func TestHintsFit80(t *testing.T) {
	h := newHarness(t, true).open()
	got := ui.FitHints(h.v.Hints(), 80)
	var pairs [][2]string
	keys := map[string]bool{}
	for _, hint := range got {
		pairs = append(pairs, [2]string{hint.Key, hint.Label})
		keys[hint.Key] = true
	}
	if w := 1 + uitest.HintsWidth(pairs); w > 80 {
		t.Errorf("hints take %d columns: %v", w, pairs)
	}
	for _, k := range []string{"y", "S", ":", "esc"} {
		if !keys[k] {
			t.Errorf("hint %q dropped at 80 columns: %v", k, pairs)
		}
	}
	full := ui.FitHints(newHarness(t, true).open().v.Hints(), 200)
	found := false
	for _, hint := range full {
		found = found || hint.Key == "enter" && hint.Label == "versions and files"
	}
	if !found {
		t.Errorf("no enter hint on a wide bar: %v", full)
	}
}

func TestPackagesNoPolling(t *testing.T) {
	h := newHarness(t, true)
	if jobs := h.v.Subscriptions(); jobs != nil {
		t.Errorf("subscriptions = %v", jobs)
	}
}

func TestRequestCount(t *testing.T) {
	h := newHarness(t, true)
	h.answer = func(_ model.Scope, o gitlab.ListPackagesOptions) (model.Page[model.Package], error) {
		pg := projectPage()
		if o.After == "" {
			pg.Next = "c1"
		}
		return pg, nil
	}
	h.open()
	n := func(want int, what string) {
		t.Helper()
		if got := len(h.requests()); got != want {
			t.Fatalf("%s: %d requests, want %d", what, got, want)
		}
	}
	n(1, "open")
	h.Press("j", "k", "j", "pgup", "g", "ctrl+x", "x", "tab")
	n(1, "moving within the page")
	h.Press("G")
	n(2, "last row reached")
	h.Press("G", "G")
	n(2, "the next page is already loaded (none left)")
	h.Press("r")
	n(3, "reload")
	if got := len(h.v.list.Pager.Items); got != 8 {
		t.Errorf("a reload replaces the rows, items = %d", got)
	}
}

func TestPackagesNextPageOnce(t *testing.T) {
	h := newHarness(t, true)
	h.answer = func(_ model.Scope, o gitlab.ListPackagesOptions) (model.Page[model.Package], error) {
		pg := projectPage()
		if o.After == "" {
			pg.Next = "c1"
		}
		return pg, nil
	}
	h.open()
	first := h.Hold("G")
	h.Hold("G")
	h.Hold("G")
	if n := len(h.requests()); n != 2 {
		t.Fatalf("pressing G while a page is in flight sent %d requests", n)
	}
	h.Deliver(first...)
	if got := len(h.v.list.Pager.Items); got != 16 {
		t.Errorf("items = %d, want both pages", got)
	}
}

func TestPackagesCursorSurvivesReload(t *testing.T) {
	h := newHarness(t, true).open()
	h.selectRow(3)
	h.answer = func(model.Scope, gitlab.ListPackagesOptions) (model.Page[model.Package], error) {
		pg := projectPage()
		pg.Items = append([]model.Package{pkg(99, "npm", "newer", "1.0.0", time.Second)}, pg.Items...)
		return pg, nil
	}
	h.Press("r")
	if p, _ := h.v.list.Selected(); p.Name != "shop-client" {
		t.Errorf("selection moved to %q", p.Name)
	}
}

func TestPackagesKeyOtherMsgs(t *testing.T) {
	h := newHarness(t, true).open()
	v, cmd := h.v.Update(ui.TickMsg{Frame: 5})
	if v != ui.View(h.v) || cmd != nil || h.v.frame != 5 {
		t.Errorf("tick: %v %v", v, cmd)
	}
	if _, cmd := h.v.Update(tea.WindowSizeMsg{}); cmd != nil {
		t.Error("unknown message returned a command")
	}
}

func TestPackagesModule(t *testing.T) {
	m := Module()
	if m.Name != "packages" || m.Alias != "pkg" || !m.NeedsProject || m.New == nil {
		t.Errorf("module = %+v", m)
	}
}

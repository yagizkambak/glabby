package environments

import (
	"context"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"gitlab.com/yagizkambak/glabby/internal/gitlab/gitlabtest"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ui"
)

func labHarness(project string, on bool) *harness {
	h := newHarness(true)
	h.fake = &gitlabtest.Fake{ListEnvironmentsFn: func(context.Context, string) ([]model.Environment, error) { return nil, nil }}
	h.v.deps.Client, h.v.deps.Project = h.fake, project
	if on {
		h.v.deps.Experiments = map[string]bool{"celebrate": true}
	}
	return h
}

func prod(id int, status string) []model.Environment {
	return []model.Environment{{
		ID: 1, Name: "production", Tier: "production", State: "available",
		Last: &model.Deployment{ID: id, IID: id, Status: status, Ref: "main", SHA: "abcd1234"},
	}}
}

func (h *harness) celebrations(items []model.Environment) []ui.CelebrateMsg {
	var out []ui.CelebrateMsg
	for _, m := range h.feed(LoadedMsg{Key: h.v.Subscriptions()[0].Key, Items: items}) {
		if c, ok := m.(ui.CelebrateMsg); ok {
			out = append(out, c)
		}
	}
	return out
}

func TestEnvironmentsProductionCelebrates(t *testing.T) {
	h := labHarness("g/p", true)
	if got := h.celebrations(prod(1, "running")); len(got) != 0 {
		t.Fatalf("first load celebrated: %v", got)
	}
	got := h.celebrations(prod(1, "success"))
	if len(got) != 1 || got[0].Kind != ui.CelebrateProduction || got[0].Name != "production" || got[0].Toast != "✓ production deployed main" {
		t.Fatalf("got %#v", got)
	}
	if got := h.celebrations(prod(1, "success")); len(got) != 0 {
		t.Fatalf("already success celebrated again: %v", got)
	}
	if got := h.celebrations(prod(2, "success")); len(got) != 1 {
		t.Fatalf("a new successful deployment must celebrate: %v", got)
	}
}

func TestEnvironmentsProjectSwitchDoesNotCelebrate(t *testing.T) {
	a := labHarness("g/a", true)
	a.celebrations(prod(1, "running"))
	b := labHarness("g/b", true) // the shell builds a fresh view for the other project
	if got := b.celebrations(prod(1, "success")); len(got) != 0 {
		t.Fatalf("first load of another project celebrated: %v", got)
	}
}

func TestEnvironmentsQuietOffAndNonProduction(t *testing.T) {
	off := labHarness("g/p", false)
	off.celebrations(prod(1, "running"))
	if got := off.celebrations(prod(1, "success")); len(got) != 0 {
		t.Fatalf("experiment off celebrated: %v", got)
	}
	on := labHarness("g/p", true)
	stg := func(status string) []model.Environment {
		e := prod(1, status)
		e[0].Name, e[0].Tier = "staging", "staging"
		return e
	}
	on.celebrations(stg("running"))
	if got := on.celebrations(stg("success")); len(got) != 0 {
		t.Fatalf("staging celebrated: %v", got)
	}
}

func TestEnvironmentsGlintRenders(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })
	h := labHarness("g/p", true)
	h.feed(LoadedMsg{Key: h.v.Subscriptions()[0].Key, Items: prod(1, "success")})
	plain := h.v.View(118, 20)
	h.feed(ui.GlintMsg{Name: "production", Frames: 20})
	h.feed(ui.TickMsg{Frame: 10}) // 10 frames in: the band covers cells 0..6 of the name
	lit := h.v.View(118, 20)
	if lit == plain {
		t.Fatal("no glint drawn")
	}
	if ansi.Strip(lit) != ansi.Strip(plain) {
		t.Fatal("the glint changed the text")
	}
	for _, line := range strings.Split(lit, "\n") {
		if ansi.StringWidth(line) > 118 {
			t.Fatalf("line wider than 118: %q", line)
		}
	}
	h.feed(ui.TickMsg{Frame: 20})
	if h.v.View(118, 20) != plain {
		t.Fatal("glint still drawn after its frames ran out")
	}
}

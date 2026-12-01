package pipeline

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"gitlab.com/yagizkambak/glabby/internal/config"
	"gitlab.com/yagizkambak/glabby/internal/gitlab/gitlabtest"
	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ui"
)

func TestGraphSummary(t *testing.T) {
	v := New(ui.Deps{
		Client:  &gitlabtest.Fake{},
		Context: config.Context{Name: "t", Host: "gitlab.com"},
		Project: "g/p",
	}, "g/p", 42).(*View)

	var sum ui.Summarizer = v
	if got := sum.Summary(80); got != "" {
		t.Fatalf("Summary before load = %q, want empty", got)
	}

	v.Update(LoadedMsg{
		Key: v.key(),
		Graph: model.PipelineGraph{
			Pipeline: model.Pipeline{
				ID:       1042,
				IID:      42,
				Ref:      "main",
				SHA:      "a1b2c3d4", // internal/gitlab shortens SHAs when it decodes them
				Status:   model.StatusSuccess,
				Duration: 83 * time.Second,
			},
		},
	})
	plain := ansi.Strip(sum.Summary(80))
	for _, want := range []string{"main", "a1b2c3d4", "✓ passed", "1:23"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("Summary = %q, missing %q", plain, want)
		}
	}
	if w := ansi.StringWidth(sum.Summary(20)); w > 20 {
		t.Fatalf("Summary did not clamp to width 20: %d", w)
	}
}

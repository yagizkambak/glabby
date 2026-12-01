package environments

import (
	"strings"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/model"
	"gitlab.com/yagizkambak/glabby/internal/ui"
	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

// QA (after the shared-helper refactor): every size fits, also with the
// celebrate glint running and with names that are long, wide or hostile.
func TestQAEnvironmentsFitEverySizeWithGlint(t *testing.T) {
	items := envFixtures()
	items = append(items,
		model.Environment{
			ID: 90, Name: "production-" + strings.Repeat("長い名前", 20), Tier: "production", State: "available",
			Last: &model.Deployment{ID: 9, IID: 9, Status: "success", Ref: "main", SHA: "abcd1234"}, ApprovalsNeeded: 3,
		},
		model.Environment{ID: 91, Name: "", Tier: "", State: "stopped"},
	)
	h := newHarness(false)
	h.feed(LoadedMsg{Key: h.v.Subscriptions()[0].Key, Items: items})
	h.feed(ui.GlintMsg{Name: "production", Frames: 400})
	uitest.CheckScreen(t, func(w, ht int) string {
		h.feed(ui.TickMsg{Frame: 7}) // a fixed frame: output must not depend on call order
		return h.v.View(w, ht)
	})
}

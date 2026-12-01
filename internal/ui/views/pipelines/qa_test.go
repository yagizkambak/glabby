package pipelines

import (
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/ui/uitest"
)

func TestQAPipelinesFitEverySize(t *testing.T) {
	v := loaded(newTestView(), fixtures())
	uitest.CheckScreen(t, func(w, h int) string { return v.View(w, h) })
}

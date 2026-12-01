package pipelines

import (
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/ui/uitest/viewtest"
)

func TestPasteIsSafe(t *testing.T) {
	d := &viewtest.Driver{View: loaded(newTestView(), nil)}
	d.AssertPasteSafe(t, 118, 24, "/")
}

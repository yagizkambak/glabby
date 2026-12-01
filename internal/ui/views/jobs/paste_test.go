package jobs

import (
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/gitlab/gitlabtest"

	"gitlab.com/yagizkambak/glabby/internal/ui/uitest/viewtest"
)

func TestPasteIsSafe(t *testing.T) {
	d := &viewtest.Driver{View: loaded(newTestView(&gitlabtest.Fake{}, false), fixtures())}
	d.AssertPasteSafe(t, 118, 24, "/")
}

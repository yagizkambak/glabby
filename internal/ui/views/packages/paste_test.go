package packages

import "testing"

func TestPasteIsSafe(t *testing.T) {
	h := newHarness(t, false).open()
	h.AssertPasteSafe(t, 118, 24, "/")
}

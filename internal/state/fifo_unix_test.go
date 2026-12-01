//go:build unix

package state

import (
	"errors"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/fsutil"
	"gitlab.com/yagizkambak/glabby/internal/fsutil/fsutiltest"
)

func TestRecentRefusesFIFO(t *testing.T) {
	fifo, link := fsutiltest.FIFOLink(t)
	for _, p := range []string{fifo, link} {
		r := Recent{Path: p}
		fsutiltest.Within(t, fifo, func() {
			if _, err := r.List("work"); !errors.Is(err, fsutil.ErrNotRegular) {
				t.Errorf("List err = %v", err)
			}
			if err := r.Add("work", "g/p"); !errors.Is(err, fsutil.ErrNotRegular) {
				t.Errorf("Add err = %v", err)
			}
		})
	}
}

//go:build unix

package auth

import (
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/fsutil/fsutiltest"
)

func TestGlabTokenIgnoresFIFO(t *testing.T) {
	fifo, link := fsutiltest.FIFOLink(t)
	for _, p := range []string{fifo, link} {
		fsutiltest.Within(t, fifo, func() {
			if got := (Resolver{GlabConfigPath: p}).glabToken("gitlab.com", env(nil)); got != "" {
				t.Errorf("token from a FIFO: len %d", len(got))
			}
		})
	}
}

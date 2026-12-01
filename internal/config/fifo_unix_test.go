//go:build unix

package config

import (
	"errors"
	"strings"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/fsutil"
	"gitlab.com/yagizkambak/glabby/internal/fsutil/fsutiltest"
)

func TestLoadRefusesFIFO(t *testing.T) {
	fifo, link := fsutiltest.FIFOLink(t)
	for _, p := range []string{fifo, link} {
		fsutiltest.Within(t, fifo, func() {
			if _, err := LoadLenient(p); err == nil || !strings.HasPrefix(err.Error(), "read config: ") || !errors.Is(err, fsutil.ErrNotRegular) {
				t.Errorf("LoadLenient err = %v", err)
			}
			if err := Update(p, func(*Config) error { return nil }); !errors.Is(err, fsutil.ErrNotRegular) {
				t.Errorf("Update err = %v", err)
			}
		})
	}
}

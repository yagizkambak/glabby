// Package downloadtest holds helpers for tests that need a running download.
package downloadtest

import (
	"context"
	"io"
	"testing"

	"gitlab.com/yagizkambak/glabby/internal/download"
	"gitlab.com/yagizkambak/glabby/internal/model"
)

// Block starts a download on mgr that stays open until the test ends. It
// returns once the transfer was opened, so Progress reports it as running.
func Block(t *testing.T, mgr *download.Manager) {
	t.Helper()
	pr, pw := io.Pipe()
	t.Cleanup(func() { _ = pw.Close() })
	opened := make(chan struct{})
	go func() {
		_, _ = mgr.Run(download.Request{
			File: download.ArtifactFile("gitlab.com", "g/p", "x", 9, model.Artifact{Name: "a.zip", Type: "archive"}),
			Open: func(context.Context, int64) (io.ReadCloser, int64, error) {
				close(opened)
				return pr, 100, nil
			},
		})
	}()
	<-opened
}

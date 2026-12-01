package ui

import (
	"context"
	"io"
	"runtime"
	"testing"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/download"
	"gitlab.com/yagizkambak/glabby/internal/model"
)

// blockingBody announces 84.2 MiB, hands out 35.1 MiB, then blocks until closed.
type blockingBody struct {
	n       int64
	release chan struct{}
}

func (b *blockingBody) Read(p []byte) (int, error) {
	if b.n > 0 {
		n := min(int64(len(p)), b.n)
		b.n -= n
		return int(n), nil
	}
	<-b.release
	return 0, io.ErrUnexpectedEOF
}
func (b *blockingBody) Close() error { return nil }

func startDownloadWith(t *testing.T, m *download.Manager) chan struct{} {
	t.Helper()
	release := make(chan struct{})
	req := download.Request{
		File: download.ArtifactFile("gitlab.com", "g/p", "build", 1, model.Artifact{Type: "archive", Name: "artifacts.zip", Size: 88 << 20}),
		Open: func(context.Context, int64) (io.ReadCloser, int64, error) {
			return &blockingBody{n: 36 << 20, release: release}, 88 << 20, nil
		},
	}
	go func() { _, _ = m.Run(req) }()
	deadline := time.Now().Add(5 * time.Second)
	for ; time.Now().Before(deadline); runtime.Gosched() {
		if p, ok := m.Progress(); ok && p.Done > 0 {
			return release
		}
	}
	t.Fatal("download did not start")
	return release
}

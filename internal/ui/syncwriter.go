package ui

import (
	"io"
	"sync"
)

// SyncWriter serialises writes to one underlying writer, so out-of-band
// terminal output (bell, OSC 52) cannot interleave with a renderer frame.
type SyncWriter struct {
	mu sync.Mutex
	w  termFile
}

// termFile is what the program output must stay: bubbletea only treats its
// output as a terminal (size queries, resize events) when it is a term.File.
type termFile interface {
	io.ReadWriteCloser
	Fd() uintptr
}

// NewSyncWriter wraps w.
func NewSyncWriter(w termFile) *SyncWriter { return &SyncWriter{w: w} }

// Write holds the lock for the whole write.
func (s *SyncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

// Fd returns the underlying descriptor (term.File).
func (s *SyncWriter) Fd() uintptr { return s.w.Fd() }

// Read passes through (term.File).
func (s *SyncWriter) Read(p []byte) (int, error) { return s.w.Read(p) }

// Close passes through (term.File).
func (s *SyncWriter) Close() error { return s.w.Close() }

package ui

import (
	"bytes"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/charmbracelet/x/term"
)

// slowWriter writes byte by byte, so unserialised callers would interleave.
type slowWriter struct{ buf bytes.Buffer }

func (s *slowWriter) Read([]byte) (int, error) { return 0, nil }
func (s *slowWriter) Close() error             { return nil }
func (s *slowWriter) Fd() uintptr              { return 0 }

func (s *slowWriter) Write(p []byte) (int, error) {
	for _, b := range p {
		s.buf.WriteByte(b)
		time.Sleep(time.Microsecond)
	}
	return len(p), nil
}

func TestSyncWriterSerialisesWrites(t *testing.T) {
	sw := &slowWriter{}
	w := NewSyncWriter(sw)
	var wg sync.WaitGroup
	for _, c := range []string{"a", "b", "c", "d"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 5 {
				_, _ = w.Write([]byte(strings.Repeat(c, 50)))
			}
		}()
	}
	wg.Wait()
	s := sw.buf.String()
	for i := 0; i < len(s); i += 50 {
		if s[i:i+50] != strings.Repeat(s[i:i+1], 50) {
			t.Fatalf("interleaved at %d: %q", i, s[i:i+50])
		}
	}
}

var _ term.File = NewSyncWriter(os.Stdout)

func TestSyncWriterIsTermFile(t *testing.T) {
	var w any = NewSyncWriter(os.Stdout)
	if _, ok := w.(term.File); !ok {
		t.Fatal("SyncWriter must satisfy term.File or bubbletea loses the terminal")
	}
}

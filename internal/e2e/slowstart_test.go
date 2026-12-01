//go:build linux

package e2e

import (
	"testing"
	"time"
)

// startupWithin is how long a slow answer to the start-up token check may keep
// the screen blank: the check gives up after 20 s, and the UI comes after it.
const startupWithin = 30 * time.Second

// TestSlowStartupCheckCanBeInterrupted answers the token check one byte per
// second. The UI is not there yet, and ctrl+c must end the process at once.
func TestSlowStartupCheckCanBeInterrupted(t *testing.T) {
	t.Parallel()
	gl := newFake(t, true, answerOn("scopes", streamSlow))
	w := newWorld(t, gl)
	s := w.start()
	// positive control: the check is under way, and the UI is not drawn
	deadline := time.Now().Add(waitDefault)
	for gl.count("scopes") == 0 && time.Now().Before(deadline) {
		time.Sleep(pollEvery)
	}
	if gl.count("scopes") == 0 {
		t.Fatal("the app never asked for the token check")
	}
	if s.exited() {
		t.Fatal("the app ended before the slow answer")
	}
	s.quit()
	w.mustNotLeak()
}

// TestSlowStartupCheckStartsTheUI waits for the slow check to give up. The UI
// then appears within startupWithin, answers keys, asks for nothing in a loop
// and leaks nothing.
func TestSlowStartupCheckStartsTheUI(t *testing.T) {
	if testing.Short() {
		t.Skip("waits for the 20 s limit of the check")
	}
	t.Parallel()
	gl := newFake(t, true, answerOn("scopes", streamSlow))
	w := newWorld(t, gl)
	s := w.start()
	s.mustSee("shop-api", startupWithin)
	if !s.answersKeys(2 * time.Second) {
		t.Fatalf("no answer to a key; screen:\n%s", tail(s.text(), 600))
	}
	if n := gl.count("scopes"); n < 1 || n > 3 {
		t.Fatalf("%d token checks", n)
	}
	if peak := s.peakRSSKiB(); peak > peakRSSLimitKiB {
		t.Fatalf("peak RSS %d KiB is over %d KiB", peak, peakRSSLimitKiB)
	}
	cleanScreen(t, s, false)
	s.quit()
	w.mustNotLeak()
}

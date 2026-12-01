package telemetry

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// seeded is a store in generation memGen holding the given days.
func seeded(days ...string) *memStore {
	st := &memStore{data: Data{Gen: memGen, Days: map[string]*Counts{}}}
	for _, d := range days {
		st.data.Days[d] = &Counts{Screens: map[string]int{"pipelines": 1}}
	}
	return st
}

// TestFlushKeepWindowBoundaries pins the edges of the one-year / skew window
// on a fixed "today" of 2026-11-30: a day exactly a year old is still sent, one
// day older is deleted unsent; tomorrow is kept (a little clock skew), the day
// after is deleted.
func TestFlushKeepWindowBoundaries(t *testing.T) {
	st := seeded("2025-11-29", "2025-11-30", "2026-11-30", "2026-12-01", "2026-12-02")
	c := counter(st, "2026-11-30")
	s := &captureSender{}
	if err := c.Flush(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	if len(s.got) != 1 || s.got[0].Day != "2025-11-30" {
		t.Fatalf("sent %+v, want only the day exactly one year back", s.got)
	}
	for _, gone := range []string{"2025-11-29", "2026-12-02"} {
		if _, ok := st.data.Days[gone]; ok {
			t.Errorf("day %s is outside the window and must be deleted", gone)
		}
	}
	for _, kept := range []string{"2026-11-30", "2026-12-01"} {
		if _, ok := st.data.Days[kept]; !ok {
			t.Errorf("day %s is inside the window and must stay", kept)
		}
	}
}

// TestPendingKeepWindowBoundaries is the same window for `telemetry show`,
// which must print exactly what Flush would send (plus today).
func TestPendingKeepWindowBoundaries(t *testing.T) {
	c := counter(seeded("2025-11-29", "2025-11-30", "2026-11-30", "2026-12-01"), "2026-11-30")
	var days []string
	for _, p := range c.Pending() {
		days = append(days, p.Day)
	}
	if len(days) != 2 || days[0] != "2025-11-30" || days[1] != "2026-11-30" {
		t.Fatalf("pending days %v, want [2025-11-30 2026-11-30]", days)
	}
}

// nthFailSender fails the n-th call (1-based) and records every call.
type nthFailSender struct {
	calls []string
	n     int
}

func (s *nthFailSender) Send(_ context.Context, p Payload) error {
	s.calls = append(s.calls, p.Day)
	if len(s.calls) == s.n {
		return errors.New("down")
	}
	return nil
}

// TestFlushStopsAtTheFirstFailure: one failure ends the start (no hammering a
// down server), the days before it are gone, the failed day and later ones stay.
func TestFlushStopsAtTheFirstFailure(t *testing.T) {
	st := seeded("2026-11-20", "2026-11-21", "2026-11-22", "2026-11-23")
	c := counter(st, "2026-11-30")
	s := &nthFailSender{n: 2}
	if err := c.Flush(t.Context(), s); err == nil {
		t.Fatal("want the send error")
	}
	if len(s.calls) != 2 {
		t.Fatalf("calls %v: a failure must end the start", s.calls)
	}
	if _, ok := st.data.Days["2026-11-20"]; ok {
		t.Error("the accepted day was kept")
	}
	for _, d := range []string{"2026-11-21", "2026-11-22", "2026-11-23"} {
		if _, ok := st.data.Days[d]; !ok {
			t.Errorf("day %s must stay for the next start", d)
		}
	}
}

// TestDisabledCounterLeavesNoFileAtAll drives every entry point of a disabled
// counter against a real FileStore: the state directory must not even exist.
func TestDisabledCounterLeavesNoFileAtAll(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	fs := NewFileStore(filepath.Join(dir, "telemetry.json"))
	c := New(fs, func() bool { return false }, clockAt("2026-11-30"))
	c.SetMeta(testMeta())
	c.Screen("pipelines")
	c.Action("retry_job")
	if err := c.Persist(); err != nil {
		t.Fatal(err)
	}
	if err := c.Flush(t.Context(), &captureSender{}); err != nil {
		t.Fatal(err)
	}
	_ = c.Pending()
	stop := c.Run(time.Millisecond)
	stop()
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a disabled counter created %s (err %v)", dir, err)
	}
}

// TestCountsSplitAtMidnightInOneRun: a run that crosses midnight counts into
// both days; the next start sends only the finished one.
func TestCountsSplitAtMidnightInOneRun(t *testing.T) {
	now := time.Date(2026, 11, 29, 23, 59, 0, 0, time.Local)
	fs := fileStore(t)
	c := New(fs, yes, func() time.Time { return now })
	c.SetMeta(testMeta())
	c.SyncGeneration()
	c.Screen("pipelines")
	now = now.Add(2 * time.Minute) // 00:01 on the 30th
	c.Screen("pipelines")
	c.Screen("jobs")
	mustPersist(t, c)
	d, err := fs.Load()
	if err != nil {
		t.Fatal(err)
	}
	if d.Days["2026-11-29"].Screens["pipelines"] != 1 || d.Days["2026-11-30"].Screens["pipelines"] != 1 || d.Days["2026-11-30"].Screens["jobs"] != 1 {
		t.Fatalf("days %+v %+v", d.Days["2026-11-29"], d.Days["2026-11-30"])
	}
	next := counter(fs, "2026-11-30")
	s := &captureSender{}
	if err := next.Flush(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	if len(s.got) != 1 || s.got[0].Day != "2026-11-29" || s.got[0].Screens["pipelines"] != 1 {
		t.Fatalf("sent %+v", s.got)
	}
}

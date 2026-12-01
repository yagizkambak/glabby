package telemetry

import (
	"sync/atomic"
	"testing"
)

// putDay writes one stored day behind the counters' back, under the current
// generation.
func (r *rig) putDay(day, screen string) {
	r.t.Helper()
	if err := r.store.Update(func(d *Data) {
		d.Days[day] = &Counts{Screens: map[string]int{screen: 1}}
	}); err != nil {
		r.t.Fatal(err)
	}
}

// A name already in the state file that is not one of the app's screens is
// neither sent nor shown.
func TestStoredScreenNamesOutsideTheListAreNotSentOrShown(t *testing.T) {
	r := newRig(t)
	r.newID()
	a := r.start()
	a.SetScreens([]string{"pipelines", "merge_requests"})
	r.putDay("2026-11-26", "my_secret_project")
	r.putDay("2026-11-27", "pipelines")
	if err := r.store.Update(func(d *Data) { d.Days["2026-11-27"].Screens["mergerequests"] = 3 }); err != nil {
		t.Fatal(err)
	}
	check := func(what string, ps []Payload) {
		t.Helper()
		if len(ps) != 2 || len(ps[0].Screens) != 0 || len(ps[1].Screens) != 1 || ps[1].Screens["pipelines"] != 1 {
			t.Fatalf("%s: %+v", what, ps)
		}
	}
	r.setDay("2026-11-28")
	check("shown", a.Pending())
	r.flush(a, "2026-11-28")
	check("sent", r.sent)
}

// An opt-out that lands after the flush began creates no install id and leaves
// the file alone.
func TestFlushCreatesNoIDAfterAnOptOut(t *testing.T) {
	r := newRig(t)
	a := r.start()
	a.Screen("old")
	r.persist(a)
	r.putDay("2024-01-01", "junk")
	asked := false
	a.SetIDSource(func() (string, error) { asked = true; return InstallID(r.dir) })
	a.store = &flipStore{FileStore: r.store, flipped: &atomic.Bool{}, cfgOn: &r.cfgOn}
	r.flush(a, "2026-11-28")
	if asked {
		t.Fatal("an install id was created after the opt-out")
	}
	if days := r.stored(); len(days) != 2 {
		t.Fatalf("days %v: the file was written after the opt-out", days)
	}
	r.wantWire()
}

// The same when the counter itself was turned off in this process.
func TestFlushCreatesNoIDAfterTheCounterWasTurnedOff(t *testing.T) {
	r := newRig(t)
	a := r.start()
	a.consent = nil // only IsEnabled can stop it
	a.Screen("old")
	r.persist(a)
	asked := false
	a.SetIDSource(func() (string, error) { asked = true; return InstallID(r.dir) })
	a.store = &movingStore{FileStore: r.store, move: func() { a.on.Store(false) }}
	r.flush(a, "2026-11-28")
	if asked {
		t.Fatal("an install id was created after the counter was turned off")
	}
}

// Once the choice reads off a flush does nothing, not even house-keeping.
func TestFlushTouchesNothingWhenTheChoiceIsOff(t *testing.T) {
	r := newRig(t)
	a := r.start()
	a.Screen("old")
	r.persist(a)
	r.putDay("2024-01-01", "a")
	r.cfgOn.Store(false)
	r.flush(a, "2026-11-28")
	if days := r.stored(); len(days) != 2 {
		t.Fatalf("days %v, want both kept", days)
	}
	r.wantWire()
}

// movingStore starts a new generation, with an old day in it, right after the
// flush has read the file.
type movingStore struct {
	*FileStore
	move func()
}

func (m *movingStore) Load() (Data, error) {
	d, err := m.FileStore.Load()
	if m.move != nil {
		move := m.move
		m.move = nil
		move()
	}
	return d, err
}

func TestFlushDropsJunkDaysOfItsOwnGenerationOnly(t *testing.T) {
	r := newRig(t)
	a := r.start()
	a.Screen("old")
	r.persist(a)
	r.putDay("2024-01-01", "a")
	a.store = &movingStore{FileStore: r.store, move: func() {
		r.reset()
		r.putDay("2024-01-01", "b")
	}}
	r.setDay("2026-11-28")
	if err := a.Flush(t.Context(), idleSender(&countingClient{})); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.stored()["2024-01-01"]; !ok {
		t.Fatal("a day of another generation was deleted")
	}
}

func TestFlushKeepsTheOldestAllowedDay(t *testing.T) {
	r := newRig(t)
	a := r.start()
	r.setDay("2026-11-28")
	oldest := r.now().AddDate(0, 0, -keepDays)
	r.putDay(oldest.Format(dayLayout), "kept")
	r.putDay(oldest.AddDate(0, 0, -1).Format(dayLayout), "dropped")
	r.putDay(r.now().AddDate(0, 0, 1).Format(dayLayout), "tomorrow")
	r.putDay(r.now().AddDate(0, 0, 2).Format(dayLayout), "future")
	if err := a.Flush(t.Context(), idleSender(&countingClient{})); err != nil {
		t.Fatal(err)
	}
	days := r.stored()
	if len(days) != 2 || days[oldest.Format(dayLayout)] == nil || days["2026-11-29"] == nil {
		t.Fatalf("days %v", days)
	}
}

package telemetry

import (
	"errors"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

// Each guard below has a test that exercises it alone, so removing one of two
// guards that cover each other is still seen.

func TestSetEnabledFalseTurnsOffAndDropsTheDelta(t *testing.T) {
	st := &memStore{}
	c := counter(st, "2026-11-27")
	c.Screen("a")
	if err := c.SetEnabled(false); err != nil {
		t.Fatal(err)
	}
	if c.IsEnabled() {
		t.Fatal("still enabled after SetEnabled(false)")
	}
	if len(c.delta.Days) != 0 {
		t.Fatal("the delta survived SetEnabled(false)")
	}
	c.Screen("a")
	if len(c.delta.Days) != 0 {
		t.Fatal("counted after SetEnabled(false)")
	}
}

func TestSetEnabledTrueTakesTheStoresGeneration(t *testing.T) {
	r := newRig(t)
	if err := r.store.Bump(nil); err != nil {
		t.Fatal(err)
	}
	d, _ := r.store.Load()
	c := New(r.store, func() bool { return false }, r.now)
	c.SetMeta(testMeta())
	if err := c.SetEnabled(true); err != nil {
		t.Fatal(err)
	}
	if c.genOf() != d.Gen {
		t.Fatalf("generation %d, want the store's %d", c.genOf(), d.Gen)
	}
	c.Screen("a")
	r.persist(c)
	if len(r.stored()) != 1 {
		t.Fatal("the first counts after a yes did not reach the file")
	}
}

// failingUpdate is a store that cannot be written or locked at start.
type failingUpdate struct{ memStore }

func (f *failingUpdate) Update(func(*Data)) error { return errors.New("locked") }

func (f *failingUpdate) UpdateWithin(time.Duration, func(*Data)) error { return errors.New("locked") }

func TestSyncGenerationWithoutAStoreIsUnknown(t *testing.T) {
	c := New(&failingUpdate{}, yes, clockAt("2026-11-27"))
	c.SyncGeneration()
	if c.genOf() != genUnknown {
		t.Fatalf("generation %d, want unknown", c.genOf())
	}
}

func TestFlushOfAnotherGenerationAsksForNoID(t *testing.T) {
	r := newRig(t)
	a := r.start()
	r.reset()
	b := r.start()
	b.Screen("new")
	r.persist(b)
	asked := false
	a.SetIDSource(func() (string, error) { asked = true; return InstallID(r.dir) })
	r.flush(a, "2026-11-28")
	if asked {
		t.Fatal("a stale counter went on to ask for the install id")
	}
	r.wantWire()
}

func TestSendStopsWhenTheCounterMovedGeneration(t *testing.T) {
	r := newRig(t)
	r.newID()
	a := r.start()
	a.Screen("old")
	r.persist(a)
	inner := a.idFn
	a.SetIDSource(func() (string, error) { a.setGen(42); return inner() })
	r.flush(a, "2026-11-28")
	r.wantWire()
}

// loadFailsAfter makes every Load from the nth on fail.
type loadFailsAfter struct {
	*FileStore
	n, seen atomic.Int32
}

func (l *loadFailsAfter) Load() (Data, error) {
	if l.seen.Add(1) > l.n.Load() {
		return Data{}, errors.New("read error")
	}
	return l.FileStore.Load()
}

func TestSendStopsWhenTheStoreCannotBeRead(t *testing.T) {
	r := newRig(t)
	r.newID()
	a := r.start()
	a.Screen("old")
	r.persist(a)
	flaky := &loadFailsAfter{FileStore: r.store}
	flaky.n.Store(1) // Flush's own read works, the check before the send does not
	a.store = flaky
	r.flush(a, "2026-11-28")
	r.wantWire()
}

func TestSendStopsWhenTheCounterWasTurnedOff(t *testing.T) {
	r := newRig(t)
	r.newID()
	a := r.start()
	a.consent = nil // only IsEnabled can stop it
	a.Screen("old")
	r.persist(a)
	inner := a.idFn
	a.SetIDSource(func() (string, error) { a.on.Store(false); return inner() })
	r.flush(a, "2026-11-28")
	r.wantWire()
}

func TestDeleteDaysOnlyInItsOwnGeneration(t *testing.T) {
	r := newRig(t)
	a := r.start()
	a.Screen("x")
	r.persist(a)
	d, _ := r.store.Load()
	if err := a.deleteDays(d.Gen+1, []string{"2026-11-27"}); err != nil {
		t.Fatal(err)
	}
	if len(r.stored()) != 1 {
		t.Fatal("another generation's day was deleted")
	}
	if err := a.deleteDays(d.Gen, []string{"2026-11-27"}); err != nil || len(r.stored()) != 0 {
		t.Fatalf("own day not deleted: %v %+v", err, r.stored())
	}
}

func TestRestoreOnlyIntoItsOwnGeneration(t *testing.T) {
	c := counter(&memStore{}, "2026-11-27")
	g := c.genOf()
	batch := Data{Gen: g + 1, Days: map[string]*Counts{"2026-11-27": {Screens: map[string]int{"a": 1}}}}
	c.restore(batch)
	if len(c.delta.Days) != 0 {
		t.Fatal("a batch of another generation was restored")
	}
	batch.Gen = g
	c.restore(batch)
	if len(c.delta.Days) != 1 {
		t.Fatal("a batch of the own generation was not restored")
	}
}

func TestAdoptOnlyFromTheExpectedGeneration(t *testing.T) {
	c := counter(&memStore{}, "2026-11-27")
	c.setGen(5)
	c.Screen("a")
	c.adopt(4, 9)
	if c.genOf() != 5 || len(c.delta.Days) != 1 {
		t.Fatalf("adopted from the wrong generation: %d", c.genOf())
	}
	c.adopt(5, 0)
	if c.genOf() != 5 {
		t.Fatal("adopted generation 0")
	}
	c.adopt(5, 9)
	if c.genOf() != 9 || len(c.delta.Days) != 0 {
		t.Fatalf("generation %d, delta %d days", c.genOf(), len(c.delta.Days))
	}
}

func TestPendingIgnoresADeltaOfAnotherGeneration(t *testing.T) {
	st := &memStore{}
	c := counter(st, "2026-11-27")
	c.Screen("a")
	st.mu.Lock()
	st.data = Data{Gen: c.genOf() + 1, Days: map[string]*Counts{}}
	st.mu.Unlock()
	if got := c.Pending(); len(got) != 0 {
		t.Fatalf("pending shows counts of an ended epoch: %+v", got)
	}
}

func TestBumpRunsAfterOnlyOnceTheGenerationIsWritten(t *testing.T) {
	r := newRig(t)
	before, _ := r.store.Load()
	var inside uint64
	err := r.store.Bump(func() error {
		d, _ := r.store.Load()
		inside = d.Gen
		return nil
	})
	if err != nil || inside == 0 || inside == before.Gen {
		t.Fatalf("after saw generation %d (before %d, err %v)", inside, before.Gen, err)
	}
}

func TestBumpWithAFailingWriteDoesNothingMore(t *testing.T) {
	r := newRig(t)
	id := r.newID()
	r.store.write = func(string, []byte, os.FileMode) error { return errors.New("disk full") }
	ran := false
	if err := r.store.Bump(func() error { ran = true; return nil }); err == nil || ran {
		t.Fatalf("err %v, after ran %v", err, ran)
	}
	if _, err := Reset(r.store, r.dir); err == nil {
		t.Fatal("reset reported success without a write")
	}
	if got, _ := ReadInstallID(r.dir); got != id {
		t.Fatal("the id was replaced although the counts could not be cleared")
	}
}

func TestIdleSenderIsRecognised(t *testing.T) {
	if i, ok := HTTPSender("", nil).(interface{ idle() bool }); !ok || !i.idle() {
		t.Fatal("an empty endpoint is not idle")
	}
	if i, ok := HTTPSender("https://x.example", nil).(interface{ idle() bool }); !ok || i.idle() {
		t.Fatal("a real endpoint is idle")
	}
}

// zeroStore answers every call with generation 0, as a store that lost its
// token would, so the counter's own refusal of 0 is what is tested.
type zeroStore struct {
	merged  bool
	zeroDay Data
}

func (z *zeroStore) Load() (Data, error) { return Data{Days: map[string]*Counts{}}, nil }
func (z *zeroStore) Update(fn func(*Data)) error {
	return z.UpdateWithin(time.Second, fn)
}

func (z *zeroStore) UpdateWithin(_ time.Duration, fn func(*Data)) error {
	d := Data{Days: map[string]*Counts{}}
	fn(&d)
	z.merged = len(d.Days) > 0
	return nil
}
func (z *zeroStore) Clear() error            { return nil }
func (z *zeroStore) Bump(func() error) error { return nil }

func TestBatchTaggedZeroIsNotMergedEvenIntoGenerationZero(t *testing.T) {
	z := &zeroStore{}
	c := New(z, yes, clockAt("2026-11-27")) // generation 0, never synced
	c.Screen("a")
	if err := c.Persist(); err != nil {
		t.Fatal(err)
	}
	if z.merged {
		t.Fatal("a batch tagged 0 matched a store at 0")
	}
}

func TestHoldsRefusesGenerationZero(t *testing.T) {
	c := New(&zeroStore{}, yes, clockAt("2026-11-27"))
	if c.holds(0) {
		t.Fatal("generation 0 holds")
	}
}

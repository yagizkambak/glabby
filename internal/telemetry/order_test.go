package telemetry

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/fsutil"
)

// flipStore does the real work of a call and then turns the persisted choice
// off, as another terminal's "save off, clear, bump" would between this
// process's calls. before makes the flip come first instead.
type flipStore struct {
	*FileStore
	flipped *atomic.Bool
	cfgOn   *atomic.Bool
	before  bool
}

func (f *flipStore) flip() { f.cfgOn.Store(false); f.flipped.Store(true) }

func (f *flipStore) Load() (Data, error) {
	d, err := f.FileStore.Load()
	f.flip()
	return d, err
}

func (f *flipStore) UpdateWithin(w time.Duration, fn func(*Data)) error {
	if f.before {
		f.flip()
	}
	err := f.FileStore.UpdateWithin(w, fn)
	if !f.before {
		f.flip()
	}
	return err
}

// orderRig is a counter whose store flips the choice off during its start.
type orderRig struct {
	*rig
	c       *Counter
	flipped atomic.Bool
}

// newOrderRig wires a counter like wireTelemetry: the choice was read as on,
// then the generation is read (and the choice changes meanwhile).
func newOrderRig(t *testing.T, enabled bool, haveGen bool) *orderRig {
	t.Helper()
	o := &orderRig{rig: newRig(t)}
	if haveGen {
		if err := o.store.Bump(nil); err != nil {
			t.Fatal(err)
		}
	}
	fs := &flipStore{FileStore: o.store, flipped: &o.flipped, cfgOn: &o.cfgOn}
	o.c = New(fs, func() bool { return enabled }, o.now)
	o.c.SetMeta(testMeta())
	o.c.SetConsent(func() bool {
		if !o.flipped.Load() {
			t.Error("the choice was read before the generation")
		}
		return o.cfgOn.Load()
	})
	return o
}

func TestSyncGenerationReadsTheChoiceAfterTheGeneration(t *testing.T) {
	for _, haveGen := range []bool{true, false} {
		o := newOrderRig(t, true, haveGen)
		if ok := o.c.SyncGeneration(); ok || o.c.IsEnabled() {
			t.Fatalf("haveGen=%v: the counter stayed on after the choice turned off (ok=%v)", haveGen, ok)
		}
	}
}

func TestSetEnabledTrueReadsTheChoiceAfterTheGeneration(t *testing.T) {
	for _, haveGen := range []bool{true, false} {
		o := newOrderRig(t, false, haveGen)
		if err := o.c.SetEnabled(true); err != nil {
			t.Fatal(err)
		}
		if o.c.IsEnabled() {
			t.Fatalf("haveGen=%v: SetEnabled(true) turned on against the choice", haveGen)
		}
	}
}

// writeCounter counts Update calls.
type writeCounter struct {
	*FileStore
	updates atomic.Int32
}

func (w *writeCounter) UpdateWithin(d time.Duration, fn func(*Data)) error {
	w.updates.Add(1)
	return w.FileStore.UpdateWithin(d, fn)
}

func (w *writeCounter) Update(fn func(*Data)) error { return w.UpdateWithin(lockWait, fn) }

func TestSyncGenerationWritesNothingOnAnUnchangedStart(t *testing.T) {
	r := newRig(t)
	if err := r.store.Bump(nil); err != nil {
		t.Fatal(err)
	}
	want, _ := r.store.Load()
	w := &writeCounter{FileStore: r.store}
	c := New(w, yes, r.now)
	if !c.SyncGeneration() {
		t.Fatal("not consented")
	}
	if w.updates.Load() != 0 || c.genOf() != want.Gen {
		t.Fatalf("updates %d, generation %d (want %d)", w.updates.Load(), c.genOf(), want.Gen)
	}
}

func TestSyncGenerationWithAStuckLockIsBounded(t *testing.T) {
	r := newRig(t)
	unlock, err := fsutil.Lock(r.store.Path() + ".lock")
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	c := New(r.store, yes, r.now)
	start := time.Now()
	c.SyncGeneration()
	if d := time.Since(start); d > 1500*time.Millisecond {
		t.Fatalf("start waited %v for the lock", d)
	}
	if c.genOf() != genUnknown {
		t.Fatalf("generation %d, want unknown", c.genOf())
	}
}

func TestPendingShowsNothingFromAFileWithoutAGeneration(t *testing.T) {
	r := newRig(t)
	raw := `{"days":{"2026-11-26":{"screens":{"pipelines":2}}}}`
	if err := os.WriteFile(r.store.Path(), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	c := New(r.store, yes, r.now)
	c.SetMeta(testMeta())
	if got := c.Pending(); len(got) != 0 {
		t.Fatalf("show lists counts flush would never send: %+v", got)
	}
}

func TestPersistWhileOffDoesNotRecreateAWipedStateDir(t *testing.T) {
	r := newRig(t)
	a := r.start()
	a.Screen("a")
	r.cfgOn.Store(false)
	if err := os.RemoveAll(r.dir); err != nil {
		t.Fatal(err)
	}
	r.persist(a)
	if _, err := os.Stat(r.dir); !os.IsNotExist(err) {
		t.Fatal("a save after an opt-out recreated the state directory")
	}
}

func TestPersistChecksTheChoiceAgainUnderTheLock(t *testing.T) {
	r := newRig(t)
	var flipped atomic.Bool
	a := r.start()
	a.store = &flipStore{FileStore: r.store, flipped: &flipped, cfgOn: &r.cfgOn, before: true}
	a.Screen("a")
	r.persist(a) // the choice turns off after the first check, before the lock
	if len(r.stored()) != 0 {
		t.Fatalf("counts were written after the opt-out: %+v", r.stored())
	}
}

func TestFlushWithoutAnEndpointStillDropsJunkDays(t *testing.T) {
	r := newRig(t)
	a := r.start()
	a.Screen("old")
	r.persist(a)
	if err := r.store.Update(func(d *Data) {
		d.Days["2024-01-01"] = &Counts{Screens: map[string]int{"a": 1}}
	}); err != nil {
		t.Fatal(err)
	}
	asked := false
	a.SetIDSource(func() (string, error) { asked = true; return InstallID(r.dir) })
	rt := &countingClient{}
	r.setDay("2026-11-28")
	if err := a.Flush(t.Context(), idleSender(rt)); err != nil {
		t.Fatal(err)
	}
	days := r.stored()
	if _, ok := days["2024-01-01"]; ok || len(days) != 1 || asked || rt.calls != 0 {
		t.Fatalf("days %v, id asked %v, network calls %d", days, asked, rt.calls)
	}
}

func TestScreenNamesOutsideTheAllowedListAreDropped(t *testing.T) {
	c := counter(&memStore{}, "2026-11-27")
	c.SetScreens([]string{"pipelines", "merge_requests"})
	for _, n := range []string{"pipelines", "merge_requests", "mergerequests", "secret_project"} {
		c.Screen(n)
	}
	k := c.delta.Days["2026-11-27"]
	if k == nil || len(k.Screens) != 2 || k.Screens["pipelines"] != 1 || k.Screens["merge_requests"] != 1 {
		t.Fatalf("counted %+v", k)
	}
}

func TestScreenWithoutAnAllowedListKeepsThePatternRule(t *testing.T) {
	c := counter(&memStore{}, "2026-11-27")
	c.Screen("Bad Name")
	c.Screen("fine")
	if k := c.delta.Days["2026-11-27"]; k == nil || len(k.Screens) != 1 {
		t.Fatalf("counted %+v", k)
	}
}

func TestResetReportsAnIDThatCouldNotBeReplaced(t *testing.T) {
	r := newRig(t)
	id := r.newID()
	a := r.start()
	a.Screen("a")
	r.persist(a)
	_ = os.Remove(r.dir + "/install_id.lock")
	if err := os.Mkdir(r.dir+"/install_id.lock", 0o700); err != nil {
		t.Fatal(err)
	}
	_, err := Reset(r.store, r.dir)
	if !errors.Is(err, ErrIDNotReplaced) {
		t.Fatalf("err %v, want ErrIDNotReplaced", err)
	}
	if len(r.stored()) != 0 {
		t.Fatal("the counts were kept")
	}
	if got, _ := ReadInstallID(r.dir); got != id {
		t.Fatal("the id changed")
	}
}

func TestDoNotTrackRule(t *testing.T) {
	for v, want := range map[string]bool{"": false, "0": false, "1": true, "true": true, " ": true} {
		if got := DoNotTrack(func(string) string { return v }); got != want {
			t.Errorf("DoNotTrack(%q) = %v", v, got)
		}
	}
}

func TestLoadAcceptsExactlyTheLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "telemetry.json")
	body := []byte(`{"gen":5,"days":{}}`)
	exact := append(body, bytes.Repeat([]byte(" "), maxStoreFile-len(body))...)
	if err := os.WriteFile(path, exact, 0o600); err != nil {
		t.Fatal(err)
	}
	if d, err := NewFileStore(path).Load(); err != nil || d.Gen != 5 {
		t.Fatalf("a file of exactly 256 KiB: %+v %v", d, err)
	}
	if err := os.WriteFile(path, append(exact, ' '), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewFileStore(path).Load(); err == nil {
		t.Fatal("a file one byte over the limit was accepted")
	}
}

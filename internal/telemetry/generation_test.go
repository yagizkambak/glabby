package telemetry

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/fsutil"
)

// rig is one machine: a state directory shared by several counters (the
// running instances), a config that says on or off, a clock the test moves and
// a sender that records what would go on the wire.
type rig struct {
	t     *testing.T
	dir   string
	store *FileStore
	cfgOn atomic.Bool
	mu    sync.Mutex
	day   string
	sent  []Payload
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{t: t, dir: t.TempDir(), day: "2026-11-27"}
	r.store = NewFileStore(filepath.Join(r.dir, "telemetry.json"))
	r.store.wait = 100 * time.Millisecond
	r.cfgOn.Store(true)
	return r
}

func (r *rig) now() time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	tm, err := time.ParseInLocation("2006-01-02 15:04", r.day+" 10:00", time.Local)
	if err != nil {
		panic(err)
	}
	return tm
}

func (r *rig) setDay(d string) { r.mu.Lock(); r.day = d; r.mu.Unlock() }

// start is a new instance, started the way wireTelemetry does it.
func (r *rig) start() *Counter {
	c := New(r.store, r.cfgOn.Load, r.now)
	c.SetMeta(Meta{Version: "0.5.0", OS: "linux", Arch: "amd64", Theme: "tech-innovation"})
	c.SetConsent(r.cfgOn.Load)
	c.SetIDSource(func() (string, error) { return InstallID(r.dir) })
	c.SetIDPeek(func() string { id, _ := ReadInstallID(r.dir); return id })
	if c.IsEnabled() {
		c.SyncGeneration()
	}
	return c
}

// choose is what `config set-telemetry` does.
func (r *rig) choose(on bool) {
	r.t.Helper()
	if on {
		if err := r.store.Bump(nil); err != nil {
			r.t.Fatal(err)
		}
		r.cfgOn.Store(true)
		return
	}
	r.cfgOn.Store(false)
	if err := r.store.Clear(); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) reset() {
	r.t.Helper()
	if _, err := Reset(r.store, r.dir); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) send(_ context.Context, p Payload) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sent = append(r.sent, p)
	return nil
}

// flush runs a flush on day with the recording sender.
func (r *rig) flush(c *Counter, day string) {
	r.t.Helper()
	r.setDay(day)
	if err := c.Flush(r.t.Context(), funcSender(func(p Payload) error { return r.send(r.t.Context(), p) })); err != nil {
		r.t.Fatal(err)
	}
}

// wire is the exact set of payloads sent, as "day screen=n,..." lines.
func (r *rig) wire() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []string{}
	for _, p := range r.sent {
		out = append(out, shape(p))
	}
	sort.Strings(out)
	return out
}

func shape(p Payload) string {
	parts := []string{}
	for k, v := range p.Screens {
		parts = append(parts, fmt.Sprintf("%s=%d", k, v))
	}
	sort.Strings(parts)
	return p.Day + " " + strings.Join(parts, ",")
}

func (r *rig) wantWire(want ...string) {
	r.t.Helper()
	if got := r.wire(); !slices.Equal(got, append([]string{}, want...)) {
		r.t.Fatalf("on the wire: %q, want %q", got, want)
	}
}

func (r *rig) stored() map[string]*Counts {
	r.t.Helper()
	d, err := r.store.Load()
	if err != nil {
		r.t.Fatal(err)
	}
	return d.Days
}

func (r *rig) persist(cs ...*Counter) {
	r.t.Helper()
	for _, c := range cs {
		if err := c.Persist(); err != nil {
			r.t.Fatal(err)
		}
	}
}

func (r *rig) newID() string {
	r.t.Helper()
	id, err := InstallID(r.dir)
	if err != nil {
		r.t.Fatal(err)
	}
	return id
}

func TestResetBeforeAnyIDDropsEarlierCounts(t *testing.T) {
	r := newRig(t)
	a, b := r.start(), r.start()
	a.Screen("old")
	b.Screen("old")
	r.reset() // no id exists yet: the first-id gap
	r.persist(a, b)
	if len(r.stored()) != 0 {
		t.Fatalf("counts from before the reset were saved: %+v", r.stored())
	}
	a.Screen("new")
	b.Screen("new")
	r.persist(a, b)
	r.flush(a, "2026-11-28")
	r.wantWire("2026-11-27 new=2")
}

func TestResetBetweenLoadAndIDLookupSendsNothing(t *testing.T) {
	r := newRig(t)
	r.newID()
	a, b := r.start(), r.start()
	b.Screen("old")
	r.persist(b)
	a.SetIDSource(func() (string, error) {
		r.reset() // lands after Flush read the file, before it asks for the id
		return InstallID(r.dir)
	})
	r.flush(a, "2026-11-28")
	r.wantWire()
}

func TestResetBetweenIDLookupAndSendSendsNothing(t *testing.T) {
	r := newRig(t)
	r.newID()
	a := r.start()
	a.Screen("old")
	r.persist(a)
	inner := a.idFn
	a.SetIDSource(func() (string, error) { id, err := inner(); r.reset(); return id, err })
	r.flush(a, "2026-11-28")
	r.wantWire()
}

func TestResetWithTheLockHeldChangesNothing(t *testing.T) {
	r := newRig(t)
	id := r.newID()
	a := r.start()
	a.Screen("old")
	unlock, err := fsutil.Lock(r.store.Path() + ".lock") // a stuck holder
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Reset(r.store, r.dir); err == nil {
		t.Fatal("reset claimed success without the lock")
	}
	if a.persist(50*time.Millisecond, true) == nil {
		t.Fatal("persist claimed success without the lock")
	}
	unlock()
	if got, _ := ReadInstallID(r.dir); got != id {
		t.Fatal("a failed reset replaced the id")
	}
	// The reset happens once the holder is gone; what A still holds is old.
	r.reset()
	r.persist(a)
	if len(r.stored()) != 0 {
		t.Fatalf("counts from before the reset were saved: %+v", r.stored())
	}
	a.Screen("new")
	r.persist(a)
	r.flush(a, "2026-11-28")
	r.wantWire("2026-11-27 new=1")
}

func TestWriteErrorAfterTheChangeWasNoticedKeepsNothingStale(t *testing.T) {
	r := newRig(t)
	r.newID()
	a := r.start()
	a.Screen("old")
	r.reset()
	var fail atomic.Bool
	fail.Store(true)
	r.store.write = func(path string, data []byte, perm os.FileMode) error {
		if fail.Load() {
			return errors.New("disk full")
		}
		return fsutil.WriteFileAtomic(path, data, perm)
	}
	if a.Persist() == nil {
		t.Fatal("the failed write was not reported")
	}
	a.Screen("old") // counted after the failed try, still in the old epoch
	if a.Persist() == nil {
		t.Fatal("the failed write was not reported")
	}
	fail.Store(false)
	r.persist(a) // adopts the new generation, drops both batches
	if len(r.stored()) != 0 {
		t.Fatalf("stale counts survived a write error: %+v", r.stored())
	}
	a.Screen("new")
	r.persist(a)
	r.flush(a, "2026-11-28")
	r.wantWire("2026-11-27 new=1")
}

func TestNoIDAtAllResetThenFlush(t *testing.T) {
	r := newRig(t)
	a := r.start()
	a.Screen("old")
	r.reset()
	r.setDay("2026-11-28")
	r.persist(a)
	r.flush(a, "2026-11-29")
	r.wantWire()
	if _, ok := ReadInstallID(r.dir); ok {
		t.Fatal("an id was created with nothing to send")
	}
}

func TestOffThenOnBetweenTwoTicksDropsWhatWasCounted(t *testing.T) {
	for _, state := range []string{"state exists", "no state yet"} {
		t.Run(state, func(t *testing.T) {
			r := newRig(t)
			a := r.start()
			if state == "state exists" {
				a.Screen("before")
				r.persist(a)
			}
			a.Screen("before")
			r.choose(false)
			a.Screen("whileoff") // A has not noticed
			r.choose(true)
			r.persist(a)
			if len(r.stored()) != 0 {
				t.Fatalf("counts made around an off/on cycle were saved: %+v", r.stored())
			}
			a.Screen("new")
			r.persist(a)
			r.flush(a, "2026-11-28")
			r.wantWire("2026-11-27 new=1")
		})
	}
}

func TestOnOffOnInAnotherInstance(t *testing.T) {
	r := newRig(t)
	a, b := r.start(), r.start()
	a.Screen("before")
	b.Screen("before")
	r.persist(a)
	if err := b.SetEnabled(false); err != nil { // b's user turns it off
		t.Fatal(err)
	}
	r.cfgOn.Store(false)
	a.Screen("whileoff")
	r.choose(true)
	r.persist(a, b)
	if len(r.stored()) != 0 {
		t.Fatalf("counts made while off were saved: %+v", r.stored())
	}
	c := r.start()
	c.Screen("new")
	r.persist(c)
	r.flush(c, "2026-11-28")
	r.wantWire("2026-11-27 new=1")
}

func TestOffOnCycleDuringAFlushSendsNothing(t *testing.T) {
	r := newRig(t)
	r.newID()
	a := r.start()
	a.Screen("old")
	r.persist(a)
	inner := a.idFn
	a.SetIDSource(func() (string, error) {
		r.choose(false)
		r.choose(true)
		return inner()
	})
	r.flush(a, "2026-11-28")
	r.wantWire()
}

// A file from a glabby without generations loads, but its counts are
// dropped: nothing says which epoch they belong to.
func TestStateFileFromAnOlderVersionIsReplaced(t *testing.T) {
	r := newRig(t)
	raw := `{"days":{"2026-11-26":{"version":"0.4.0","screens":{"pipelines":2}}}}`
	if err := os.WriteFile(r.store.Path(), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	if d, err := r.store.Load(); err != nil || d.Gen != 0 || len(d.Days) != 1 {
		t.Fatalf("the old file did not load: %+v %v", d, err)
	}
	a := r.start()
	a.Screen("jobs")
	r.persist(a)
	r.flush(a, "2026-11-28")
	r.wantWire("2026-11-27 jobs=1")
}

// A file that becomes unreadable under a running counter ends its epoch.
func TestUnreadableStateMeansUnknownGeneration(t *testing.T) {
	r := newRig(t)
	a := r.start()
	if err := os.WriteFile(r.store.Path(), []byte("{{{"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.Screen("lost")
	r.persist(a)
	if len(r.stored()) != 0 {
		t.Fatalf("counts were merged under an unknown generation: %+v", r.stored())
	}
	a.Screen("kept")
	r.persist(a)
	r.flush(a, "2026-11-28")
	r.wantWire("2026-11-27 kept=1")
}

func TestClearKeepsAGenerationInTheFile(t *testing.T) {
	r := newRig(t)
	a := r.start()
	a.Screen("x")
	r.persist(a)
	before, _ := r.store.Load()
	if err := r.store.Clear(); err != nil {
		t.Fatal(err)
	}
	after, err := r.store.Load()
	if err != nil || len(after.Days) != 0 || after.Gen == 0 || after.Gen == before.Gen {
		t.Fatalf("after Clear: %+v (before gen %d, err %v)", after, before.Gen, err)
	}
	if _, err := os.Stat(r.store.Path()); err != nil {
		t.Fatal("Clear removed the file that holds the generation")
	}
	// The old holder is dead.
	a.Screen("y")
	r.persist(a)
	if len(r.stored()) != 0 {
		t.Fatal("a counter from before Clear saved into the new generation")
	}
}

func TestClearOnAnUnusedStoreCreatesNothing(t *testing.T) {
	r := newRig(t)
	if err := r.store.Clear(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(r.dir + "/telemetry.json"); !os.IsNotExist(err) {
		t.Fatal("Clear created a file on a machine that never counted")
	}
}

func TestFlushOfAnInstanceStartedBeforeAResetSendsNothing(t *testing.T) {
	r := newRig(t)
	a := r.start()
	r.reset()
	b := r.start()
	b.Screen("new")
	r.persist(b)
	r.flush(a, "2026-11-28")
	r.wantWire()
	r.flush(r.start(), "2026-11-28")
	r.wantWire("2026-11-27 new=1")
}

func TestStaleBatchIsNeverMergedIntoTheNewGeneration(t *testing.T) {
	r := newRig(t)
	a := r.start()
	b := r.start()
	b.Screen("new")
	a.Screen("old")
	r.reset()
	r.persist(b) // b adopts the new generation by dropping
	b.Screen("new")
	r.persist(b)
	r.persist(a)
	if got := r.stored()["2026-11-27"]; got == nil || got.Screens["old"] != 0 || got.Screens["new"] != 1 {
		t.Fatalf("stored %+v, want only the new count", got)
	}
}

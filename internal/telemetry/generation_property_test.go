package telemetry

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"strings"
	"testing"
	"time"
)

// chaosStore is the real FileStore with failures injected: a lock that cannot
// be had, a write that fails, a read that fails. Before and after every call
// another actor may reset, turn telemetry off or on, and so on.
type chaosStore struct {
	*FileStore
	w *world
}

func (s *chaosStore) fail() bool { return s.w.rng.IntN(100) < 8 }

func (s *chaosStore) UpdateWithin(wait time.Duration, fn func(*Data)) error {
	s.w.interfere()
	s.w.raced = false // an event before the call is seen by the call
	if s.fail() {
		return errors.New("locked by another instance")
	}
	err := s.FileStore.UpdateWithin(wait, fn)
	s.w.interfere()
	return err
}

func (s *chaosStore) Update(fn func(*Data)) error { return s.UpdateWithin(lockWait, fn) }

func (s *chaosStore) Load() (Data, error) {
	s.w.raced = false
	if s.fail() {
		return Data{}, errors.New("read error")
	}
	d, err := s.FileStore.Load()
	s.w.interfere()
	return d, err
}

func (s *chaosStore) Clear() error {
	if s.fail() {
		return errors.New("locked by another instance")
	}
	return s.FileStore.Clear()
}

func (s *chaosStore) Bump(after func() error) error {
	if s.fail() {
		return errors.New("locked by another instance")
	}
	return s.FileStore.Bump(after)
}

// world is the model: the true epoch and what each event was labelled with.
// Every count is a screen named after the epoch it was made in, so the file
// and the wire can be checked against the truth.
type world struct {
	t       *testing.T
	rng     *rand.Rand
	r       *rig
	store   *chaosStore
	epoch   int  // bumped by every reset, off and on
	staleOK bool // an off whose cleanup failed: older labels may sit in the file
	offEp   map[int]bool
	cs      []*Counter
	inHook  bool
	// raced: an event fired after the last store call, so it may sit between
	// the last check before a send and the send itself. A payload that is
	// already on the wire cannot be recalled; that window is the one case the
	// invariant cannot cover.
	raced bool
	depth int
}

func label(epoch int) string {
	var b strings.Builder
	b.WriteByte('e')
	for n := epoch; ; n /= 26 {
		b.WriteByte(byte('a' + n%26))
		if n < 26 {
			break
		}
	}
	return b.String()
}

func newWorld(t *testing.T, seed uint64, n int) *world {
	r := newRig(t)
	w := &world{t: t, rng: rand.New(rand.NewPCG(seed, 7)), //nolint:gosec // a seeded test model, reproducible on purpose
		r: r, offEp: map[int]bool{}}
	r.store.write = func(path string, data []byte, perm os.FileMode) error {
		if w.rng.IntN(100) < 8 {
			return errors.New("disk full")
		}
		return os.WriteFile(path, data, perm) // no fsync: the model is sequential and a crash is a drop
	}
	w.store = &chaosStore{FileStore: r.store, w: w}
	for range n {
		w.cs = append(w.cs, w.start())
	}
	return w
}

func (w *world) start() *Counter {
	c := New(w.store, w.r.cfgOn.Load, w.r.now)
	c.SetMeta(Meta{Version: "0.5.0", OS: "linux", Arch: "amd64", Theme: "tech-innovation"})
	c.SetConsent(w.r.cfgOn.Load)
	c.SetIDSource(func() (string, error) { w.interfere(); w.raced = false; return InstallID(w.r.dir) })
	c.SetIDPeek(func() string { id, _ := ReadInstallID(w.r.dir); return id })
	if c.IsEnabled() {
		c.SyncGeneration()
	}
	return c
}

// interfere runs a random event from "another terminal", never nested.
func (w *world) interfere() {
	if w.inHook || w.rng.IntN(100) >= 12 {
		return
	}
	w.inHook, w.raced = true, true
	defer func() { w.inHook = false }()
	[]func(){w.reset, w.off, w.on, w.corrupt, w.count, w.count, w.oldBinary, w.deleteFile, w.wipe}[w.rng.IntN(9)]()
}

func (w *world) reset() {
	if _, err := Reset(w.store, w.r.dir); err == nil {
		w.epoch++
		w.staleOK = false
	}
}

func (w *world) off() {
	if !w.r.cfgOn.Load() {
		return
	}
	w.r.cfgOn.Store(false)
	w.epoch++
	w.offEp[w.epoch] = true
	if w.store.Clear() != nil {
		w.staleOK = true
		return
	}
	w.staleOK = false
}

func (w *world) on() {
	if w.r.cfgOn.Load() || w.store.Bump(nil) != nil {
		return
	}
	w.r.cfgOn.Store(true)
	w.epoch++
	w.staleOK = false
}

// oldBinary is a glabby without generations saving: the days stay, gen goes.
func (w *world) oldBinary() {
	raw, err := os.ReadFile(w.r.store.Path())
	m := map[string]json.RawMessage{}
	if err != nil || json.Unmarshal(raw, &m) != nil {
		return
	}
	delete(m, "gen")
	if out, err := json.Marshal(m); err == nil {
		_ = os.WriteFile(w.r.store.Path(), out, 0o600)
	}
}

func (w *world) deleteFile() { _ = os.Remove(w.r.store.Path()) }

// wipe removes the whole state directory: file, lock and install id.
func (w *world) wipe() { _ = os.RemoveAll(w.r.dir) }

func (w *world) corrupt() { _ = os.WriteFile(w.r.store.Path(), []byte("{{garbage"), 0o600) }

// count is a count by a random instance, labelled with the true epoch.
func (w *world) count() {
	if len(w.cs) == 0 {
		return
	}
	if c := w.cs[w.rng.IntN(len(w.cs))]; c != nil {
		c.Screen(label(w.epoch))
	}
}

func (w *world) crash() {
	if len(w.cs) == 0 {
		return
	}
	i := w.rng.IntN(len(w.cs))
	w.cs[i] = w.start()
}

func (w *world) persist() {
	if len(w.cs) == 0 {
		return
	}
	if c := w.cs[w.rng.IntN(len(w.cs))]; c != nil {
		_ = c.Persist()
	}
}

func (w *world) flush() {
	if len(w.cs) == 0 {
		return
	}
	c := w.cs[w.rng.IntN(len(w.cs))]
	w.r.setDay(fmt.Sprintf("2026-12-%02d", 1+w.rng.IntN(20)))
	_ = c.Flush(w.t.Context(), funcSender(w.wire))
}

// wire is the invariant at the moment a payload is on the wire.
func (w *world) wire(p Payload) error {
	if w.raced {
		return nil
	}
	if !w.r.cfgOn.Load() {
		w.t.Errorf("sent %s while telemetry was off", shape(p))
	}
	for k := range p.Screens {
		if k != label(w.epoch) {
			w.t.Errorf("sent %s from another epoch (now %s)", shape(p), label(w.epoch))
		}
	}
	if id, _ := ReadInstallID(w.r.dir); id != p.InstallID {
		w.t.Errorf("sent %s under %s, the id is %s", shape(p), p.InstallID, id)
	}
	return nil
}

// checkFile is the invariant for the state file after every event.
func (w *world) checkFile() {
	d, err := w.r.store.Load()
	if err != nil {
		return // corrupt: holds no counts anyone could send
	}
	for day, k := range d.Days {
		for name := range k.Screens {
			switch {
			case w.epochOf(name) < 0:
				w.t.Fatalf("state holds unknown count %q on %s", name, day)
			case w.offEp[w.epochOf(name)]:
				w.t.Fatalf("state holds %q counted while telemetry was off", name)
			case name != label(w.epoch) && !w.staleOK:
				w.t.Fatalf("state holds %q from epoch %s after a reset or choice (now %s)", name, name, label(w.epoch))
			}
		}
	}
}

func (w *world) epochOf(name string) int {
	for e := w.epoch; e >= 0; e-- {
		if label(e) == name {
			return e
		}
	}
	return -1
}

func runWorld(t *testing.T, seed uint64, steps int) {
	w := newWorld(t, seed, 3)
	ops := []func(){w.count, w.count, w.count, w.persist, w.persist, w.flush, w.reset, w.off, w.on, w.on, w.crash, w.corrupt, w.oldBinary, w.deleteFile, w.wipe}
	for range steps {
		ops[w.rng.IntN(len(ops))]()
		w.checkFile()
	}
	for _, c := range w.cs { // the way out: a last save for everyone
		_ = c.Persist()
		w.checkFile()
	}
}

// TestGenerationInvariantRandomised throws random interleavings of counting,
// saving, flushing, resets, off/on, crashes, write errors, lock timeouts and
// corrupt files at three instances on one store. Nothing counted in an epoch
// that a reset or a choice ended, or while telemetry was off, may be in the
// file or on the wire. GLABBY_SEEDS raises the number of seeds.
func TestGenerationInvariantRandomised(t *testing.T) {
	seeds := 100
	if testing.Short() {
		seeds = 8
	}
	if v := os.Getenv("GLABBY_SEEDS"); v != "" {
		if _, err := fmt.Sscan(v, &seeds); err != nil {
			t.Fatal(err)
		}
	}
	for seed := range uint64(seeds) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) { runWorld(t, seed, 150) })
	}
}

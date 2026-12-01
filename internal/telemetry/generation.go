package telemetry

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"math"
)

// Generations make "nothing counted before a reset, or while telemetry was
// off, is ever stored or sent" hold across instances, crashes and write
// errors. The state file carries one token; every reset and every on/off
// choice replaces it (Store.Bump) while it clears the counts. A counter tags
// what it counts with the token it last saw, and its counts are merged only
// into a file that still has that token. A mismatch drops them: they were
// counted in an epoch that has ended. 0 is "no generation" and never matches,
// on either side: a file that lost its token (an older glabby rewrote it, it
// was deleted) is replaced by a new generation, never read as 0 again.

// genUnknown is the token of a counter that could not read the file. newGen
// never returns it or 0.
const genUnknown = math.MaxUint64

func newGen() (uint64, error) {
	var b [8]byte
	for range 8 {
		if _, err := rand.Read(b[:]); err != nil {
			return 0, errors.New("telemetry: no randomness for a generation")
		}
		if g := binary.LittleEndian.Uint64(b[:]); g != 0 && g != genUnknown {
			return g, nil
		}
	}
	return 0, errors.New("telemetry: no randomness for a generation")
}

// emptyDelta is an empty batch for the counter's current generation. Callers
// hold c.mu.
func (c *Counter) emptyDelta() Data { return Data{Gen: c.gen, Days: map[string]*Counts{}} }

// setGen makes g the generation counts are tagged with, dropping what was
// counted under another one.
func (c *Counter) setGen(g uint64) {
	c.mu.Lock()
	c.gen = g
	c.delta = c.emptyDelta()
	c.mu.Unlock()
}

// SyncGeneration takes the store's generation for a counter that starts
// enabled. A store that already has one is only read; one that has none (a
// hand-written "on", an old file) is written once, within the quit budget, so
// the first counts are kept. It then reads the choice again and returns it:
// the config was read before the generation, and an off with half of an on in
// another terminal must not let off-counts through, so the order generation
// first, choice second must stay. It does file I/O: call it before the UI
// runs, with the consent check already set. Never call it while off.
func (c *Counter) SyncGeneration() bool {
	gen := uint64(genUnknown)
	if d, err := c.store.Load(); err == nil && d.Gen != 0 {
		gen = d.Gen
	} else if err := c.store.UpdateWithin(exitWait, func(d *Data) { gen = d.Gen }); err != nil {
		gen = genUnknown
	}
	c.setGen(gen)
	return c.consented()
}

// adopt moves a counter whose generation was found to be stale onto the
// store's, once the store was written without error. Counts made since the
// batch was taken carry the old tag and go with it.
func (c *Counter) adopt(old, now uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gen == old && now != 0 {
		c.gen = now
		c.delta = c.emptyDelta()
	}
}

// restore puts back a batch that could not be written, unless the counter has
// moved to another generation meanwhile.
func (c *Counter) restore(taken Data) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if taken.Gen == c.gen {
		mergeInto(&c.delta, taken)
	}
}

// genOf is the generation counts are tagged with.
func (c *Counter) genOf() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.gen
}

// sameGen reports whether g is the generation this counter counts under.
func (c *Counter) sameGen(g uint64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.gen == g
}

// holds reports whether the store is still in generation g: a reset or a
// choice since it was read ends it.
func (c *Counter) holds(g uint64) bool {
	d, err := c.store.Load()
	return err == nil && g != 0 && d.Gen == g && c.sameGen(g)
}

// Reset gives the install in dir a new random id and deletes the pending
// counts, both under the store lock and in that order: the counts are gone
// (and the generation changed) before the id is. A crash in between leaves the
// old id without counts, never the new id with old counts. hadID is false
// when there was no id to replace; the counts are still dropped, because an
// instance that has not sent yet would create the id and send them under it.
func Reset(store Store, dir string) (hadID bool, err error) {
	err = store.Bump(func() error {
		if _, hadID = ReadInstallID(dir); !hadID {
			return nil
		}
		if _, e := ResetInstallID(dir); e != nil {
			return ErrIDNotReplaced
		}
		return nil
	})
	return hadID, err
}

// ErrIDNotReplaced means a reset deleted the counts but could not replace the
// install id: the old id stays, without counts.
var ErrIDNotReplaced = errors.New("telemetry: the install id could not be replaced")

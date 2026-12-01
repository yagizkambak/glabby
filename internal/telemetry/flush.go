package telemetry

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"
)

const (
	exitWait        = 500 * time.Millisecond
	tickWait        = 100 * time.Millisecond // a periodic save never holds up quitting
	maxDaysPerStart = 7
	keepDays        = 365
)

// ErrBadInstallID means the install id is not a UUIDv4, so nothing is sent.
var ErrBadInstallID = errors.New("telemetry: invalid install id")

// Persist merges the counts made since the last call into the store. A failed
// merge keeps them for the next try. Nothing happens while there is nothing
// new or telemetry is off, so a disabled counter never touches the disk.
func (c *Counter) Persist() error { return c.persist(lockWait, true) }

// persist merges the unsaved counts. keep says whether counts that could not
// be written are kept for the next try (not on the way out). The batch goes
// into the store only while the store is still in the generation it was
// counted under; otherwise a reset or a choice has ended that epoch and the
// batch is dropped. The counter moves to the store's generation only after
// the store was written.
func (c *Counter) persist(wait time.Duration, keep bool) error {
	c.mu.Lock()
	taken := c.delta
	c.delta = c.emptyDelta()
	c.mu.Unlock()
	if len(taken.Days) == 0 {
		return nil
	}
	var storeGen uint64
	var stale bool
	if !c.on.Load() || !c.consented() { // off: touch no file, not even to create the directory
		return nil
	}
	err := c.store.UpdateWithin(wait, func(d *Data) {
		// The choice may turn off between the check above and the lock.
		if !c.on.Load() || !c.consented() {
			return
		}
		if storeGen, stale = d.Gen, d.Gen != taken.Gen || taken.Gen == 0; !stale {
			mergeInto(d, taken)
		}
	})
	switch {
	case err == nil && stale:
		c.adopt(taken.Gen, storeGen)
	case err != nil && keep && c.on.Load():
		c.restore(taken)
	}
	return err
}

// payloads builds one payload per selected day, oldest first. Callers hold c.mu.
func (c *Counter) payloads(d Data, id string, keep func(day string) bool) []Payload {
	days := make([]string, 0, len(d.Days))
	for day := range d.Days {
		if _, err := time.Parse(dayLayout, day); err == nil && keep(day) && d.Days[day] != nil {
			days = append(days, day)
		}
	}
	sort.Strings(days)
	out := make([]Payload, 0, len(days))
	for _, day := range days {
		k := d.Days[day]
		out = append(out, Payload{
			Schema: 1, InstallID: id, Day: day, Version: pick(versionPattern.MatchString, k.Version, c.meta.Version),
			OS: c.meta.OS, Arch: c.meta.Arch, Theme: pick(themePattern.MatchString, k.Theme, c.meta.Theme),
			Screens: clean(k.Screens, c.knownScreen),
			Actions: clean(k.Actions, func(s string) bool { return knownActions[s] }),
		})
	}
	return out
}

// pick is the first candidate that passes ok, or "" (the field is then dropped).
func pick(ok func(string) bool, candidates ...string) string {
	for _, s := range candidates {
		if ok(s) {
			return s
		}
	}
	return ""
}

// Flush sends completed days (before today), oldest first, at most 7 per
// start, and deletes each accepted day under the file lock. Days from the
// future (a skewed clock) and days older than a year are dropped. A failed day
// stays for the next start; there is no retry inside the day. It does nothing
// while disabled.
func (c *Counter) Flush(ctx context.Context, s Sender) error {
	if c == nil || s == nil || !c.IsEnabled() || !c.consented() {
		return nil
	}
	_ = c.Persist() // days that ended while the app ran
	d, err := c.store.Load()
	if err != nil {
		return err
	}
	// A reset or a choice made by another instance since this one started:
	// what is stored belongs to an epoch this counter did not count in. The
	// next start picks it up.
	if d.Gen == 0 || !c.sameGen(d.Gen) {
		return nil
	}
	i, ok := s.(interface{ idle() bool })
	junk, ps, id, err := c.plan(d, ok && i.idle())
	if len(junk) > 0 {
		_ = c.deleteDays(d.Gen, junk)
	}
	if err != nil || len(ps) == 0 {
		return err
	}
	return c.sendAll(ctx, s, ps, id, d.Gen)
}

// sendAll sends the days one by one and deletes each accepted one. It stops
// quietly when telemetry was turned off, the install id was replaced or the
// store left generation gen (a reset or a choice): the days it holds are then
// from an epoch that ended.
func (c *Counter) sendAll(ctx context.Context, s Sender, ps []Payload, id string, gen uint64) error {
	for _, p := range ps {
		// Check before every send, not only at the start. The generation is
		// read after the id was resolved: a reset changes the generation
		// before the id, so a generation that still holds here means the id
		// is the one the counts were made under.
		if !c.IsEnabled() || !c.consented() || c.idMoved(id) || !c.holds(gen) {
			return nil
		}
		p.InstallID = id
		if err := s.Send(ctx, p); err != nil {
			return err // one failure per start: no hammering a down server
		}
		if err := c.deleteDays(gen, []string{p.Day}); err != nil {
			return err
		}
	}
	return nil
}

// plan sorts the stored days into those to drop (a year old, or from the
// future) and the completed ones to send, and resolves the install id when
// there is something to send.
func (c *Counter) plan(d Data, idle bool) (junk []string, ps []Payload, id string, err error) {
	now := c.now()
	today := now.Format(dayLayout)
	oldest, newest := now.AddDate(0, 0, -keepDays).Format(dayLayout), now.AddDate(0, 0, 1).Format(dayLayout)
	for day := range d.Days {
		if day < oldest || day > newest {
			junk = append(junk, day)
		}
	}
	c.mu.Lock()
	ps = c.payloads(d, "", func(day string) bool { return day < today && day >= oldest })
	idFn, id := c.idFn, c.meta.InstallID
	c.mu.Unlock()
	ps = ps[:min(len(ps), maxDaysPerStart)]
	if len(ps) == 0 || idle { // idle: nothing can be sent, so keep the counts and create no id
		return junk, nil, "", nil
	}
	if !c.IsEnabled() || !c.consented() { // turned off since the flush began: create no id, write nothing
		return nil, nil, "", nil
	}
	if idFn != nil {
		if id, err = idFn(); err != nil {
			return junk, nil, "", err
		}
	}
	if !uuidPattern.MatchString(id) {
		return junk, nil, "", ErrBadInstallID
	}
	return junk, ps, id, nil
}

// deleteDays removes sent (or junk) days, but only from generation gen: a
// store that moved on holds other counts.
func (c *Counter) deleteDays(gen uint64, days []string) error {
	return c.store.Update(func(d *Data) {
		if d.Gen != gen {
			return
		}
		for _, day := range days {
			delete(d.Days, day)
		}
	})
}

// Run persists the counts every interval in the background until the returned
// stop is called, which saves a last time and waits. Persisting costs nothing
// while there is nothing new.
func (c *Counter) Run(interval time.Duration) (stop func()) {
	done, finished := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(finished)
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				select {
				case <-done: // quitting wins over one more periodic save
					_ = c.persist(exitWait, false)
					return
				default:
				}
				_ = c.persist(tickWait, true)
			case <-done:
				_ = c.persist(exitWait, false) // quitting never waits long
				return
			}
		}
	}()
	var once sync.Once
	return func() { once.Do(func() { close(done); <-finished }) }
}

// Package telemetry counts screen opens and actions and, when the user opted
// in, sends one anonymous daily summary. Nothing in a payload comes from
// GitLab or from the user: screens are package names, actions are the fixed
// list in names.go.
//
// Counting is memory only. Persist (a background goroutine, and once on exit)
// merges the new counts into the state file under a file lock, so several
// instances share it and the UI goroutine never touches the disk.
package telemetry

import (
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/config"
)

// State is the user's choice: "unset" until the first-run question is answered.
type State string

// The three states of the config key.
const (
	StateUnset State = "unset"
	StateOn    State = "on"
	StateOff   State = "off"
)

// StateOf reads the choice from the config. Only an empty value is unset: any
// other text that is not exactly "on" (a hand-written OFF, no, false) is a
// decision against telemetry, so it is never asked about again.
func StateOf(cfg config.Config) State {
	switch cfg.Telemetry {
	case "":
		return StateUnset
	case "on":
		return StateOn
	}
	return StateOff
}

// DoNotTrack reports whether DO_NOT_TRACK rules telemetry out: any non-empty
// value except "0".
func DoNotTrack(getenv func(string) string) bool {
	v := getenv("DO_NOT_TRACK")
	return v != "" && v != "0"
}

// Enabled reports whether counts may be recorded and sent. DO_NOT_TRACK (any
// non-empty value except "0") and --no-telemetry always win; otherwise only an
// explicit "on" enables it, so unset means off.
func Enabled(cfg config.Config, getenv func(string) string, noFlag bool) bool {
	if noFlag {
		return false
	}
	if DoNotTrack(getenv) {
		return false
	}
	return StateOf(cfg) == StateOn
}

// Recorder counts what the user does.
type Recorder interface {
	Screen(name string)
	Action(name string) // must be one of names.go; unknown names are dropped
}

// Meta is the fixed, non-personal part of a payload.
type Meta struct {
	InstallID, Version, OS, Arch, Theme string
}

const dayLayout = "2006-01-02"

// Counter is the Recorder.
type Counter struct {
	store Store
	now   func() time.Time
	on    atomic.Bool

	mu   sync.Mutex
	meta Meta
	// screens is the set of screen names that may be counted (nil: any that
	// fits the name pattern).
	screens map[string]bool
	idFn    func() (string, error)
	// consent re-reads the persisted choice (nil: always granted); it runs only
	// on background goroutines.
	consent func() bool
	// peek reads the install id on disk without creating it ("" when none): a
	// flush stops when the id it holds was replaced (generation.go is the
	// main guard; this one also covers a reset by an older glabby).
	peek func() string
	// gen is the generation (generation.go) every count in delta was made under.
	gen   uint64
	delta Data // counted here, not yet merged into the store
}

// New builds a counter whose initial state is enabled(). While it is off,
// nothing is recorded, read, written or sent.
func New(store Store, enabled func() bool, now func() time.Time) *Counter {
	c := &Counter{store: store, now: now}
	c.delta = c.emptyDelta()
	c.on.Store(enabled())
	return c
}

// SetMeta sets the version, os and the rest of the fixed fields.
func (c *Counter) SetMeta(m Meta) {
	c.mu.Lock()
	c.meta = m
	c.mu.Unlock()
}

// SetIDSource makes the install id come from fn, called only when counts are
// sent, so the id is created on first use and never while telemetry is off.
func (c *Counter) SetIDSource(fn func() (string, error)) {
	c.mu.Lock()
	c.idFn = fn
	c.mu.Unlock()
}

// SetIDPeek installs the non-creating reader of the install id on disk.
func (c *Counter) SetIDPeek(fn func() string) {
	c.mu.Lock()
	c.peek = fn
	c.mu.Unlock()
}

// idMoved reports whether the id on disk is no longer id.
func (c *Counter) idMoved(id string) bool {
	c.mu.Lock()
	peek := c.peek
	c.mu.Unlock()
	if peek == nil {
		return false
	}
	cur := peek()
	return cur != "" && cur != id
}

// SetConsent installs the check that re-reads the persisted choice (the
// config file) before counts are written or sent, so an opt-out made by
// another instance is honoured. fn does file I/O: it runs only off the UI
// goroutine.
func (c *Counter) SetConsent(fn func() bool) {
	c.mu.Lock()
	c.consent = fn
	c.mu.Unlock()
}

// consented reports whether the persisted choice still allows telemetry; a
// "no" turns this counter off for good.
func (c *Counter) consented() bool {
	c.mu.Lock()
	fn := c.consent
	c.mu.Unlock()
	if fn == nil || fn() {
		return true
	}
	c.on.Store(false)
	return false
}

// SetEnabled flips the counter, for the first-run answer. Turning it off
// discards the counts held in memory and starts a new generation in the store
// (which deletes the counts on disk and kills the ones other instances hold).
// Turning it on takes the store's current generation, so the caller bumps
// first; it does file I/O, so it runs off the UI goroutine.
func (c *Counter) SetEnabled(on bool) error {
	if on {
		if c.SyncGeneration() { // reads the choice again: it may have changed since it was saved
			c.on.Store(true)
		}
		return nil
	}
	c.on.Store(false)
	c.mu.Lock()
	c.delta = c.emptyDelta()
	c.mu.Unlock()
	return c.store.Clear()
}

// IsEnabled reports the current state.
func (c *Counter) IsEnabled() bool { return c != nil && c.on.Load() }

// Screen counts one open of the named screen.
func (c *Counter) Screen(name string) {
	if c.allowed(name) {
		c.add(name, false)
	}
}

// SetScreens limits the names that are counted, sent and shown to the given
// ones, the app's own screens, so no other string can become a key, not even
// one already in the state file. Telemetry cannot import them from the UI.
func (c *Counter) SetScreens(names []string) {
	set := make(map[string]bool, len(names))
	for _, n := range names {
		set[n] = true
	}
	c.mu.Lock()
	c.screens = set
	c.mu.Unlock()
}

func (c *Counter) allowed(name string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.knownScreen(name)
}

// knownScreen reports whether name is one of the app's screens. Callers hold
// c.mu.
func (c *Counter) knownScreen(name string) bool {
	return keyPattern.MatchString(name) && (c.screens == nil || c.screens[name])
}

// Action counts one use of the named action; names outside names.go are dropped.
func (c *Counter) Action(name string) {
	if knownActions[name] {
		c.add(name, true)
	}
}

// mapOf is the screens or the actions map of k, created on first use.
func (k *Counts) mapOf(actions bool) map[string]int {
	p := &k.Screens
	if actions {
		p = &k.Actions
	}
	if *p == nil {
		*p = map[string]int{}
	}
	return *p
}

// add counts in memory only; it runs on the UI goroutine.
func (c *Counter) add(name string, actions bool) {
	if !c.IsEnabled() {
		return
	}
	day := c.now().Format(dayLayout)
	c.mu.Lock()
	defer c.mu.Unlock()
	k := c.delta.Days[day]
	if k == nil {
		k = &Counts{Version: c.meta.Version, Theme: c.meta.Theme}
		c.delta.Days[day] = k
	}
	m := k.mapOf(actions)
	if _, ok := m[name]; !ok && len(m) >= maxKeys {
		return
	}
	m[name] = min(m[name]+1, maxValue)
}

// mergeInto adds src to dst, keeping the limits: dst's own version and theme
// win, values clamp, and a map never grows past 64 keys.
func mergeInto(dst *Data, src Data) {
	if dst.Days == nil {
		dst.Days = map[string]*Counts{}
	}
	for day, s := range src.Days {
		d := dst.Days[day]
		if d == nil {
			d = &Counts{Version: s.Version, Theme: s.Theme}
			dst.Days[day] = d
		}
		if d.Version == "" {
			d.Version = s.Version
		}
		if d.Theme == "" {
			d.Theme = s.Theme
		}
		addCounts(d.mapOf(false), s.Screens)
		addCounts(d.mapOf(true), s.Actions)
	}
}

func addCounts(dst, src map[string]int) {
	keys := make([]string, 0, len(src))
	for k := range src {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if _, ok := dst[k]; !ok && len(dst) >= maxKeys {
			continue
		}
		dst[k] = max(0, min(dst[k]+src[k], maxValue))
	}
}

// Pending returns the payloads the next flushes would send, oldest first:
// the days Flush keeps (not older than a year, not in the future) up to the
// 7 it sends per start, today's counts included though they go out once the
// day is over. For `telemetry show`. It reads the file, so call it off the UI
// goroutine.
func (c *Counter) Pending() []Payload {
	d, err := c.store.Load()
	if err != nil || d.Gen == 0 { // flush sends nothing from such a file
		d = Data{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if d.Gen == c.gen {
		mergeInto(&d, c.delta)
	}
	today := c.now().Format(dayLayout)
	oldest := c.now().AddDate(0, 0, -keepDays).Format(dayLayout)
	ps := c.payloads(d, c.meta.InstallID, func(day string) bool { return day <= today && day >= oldest })
	return ps[:min(len(ps), maxDaysPerStart)]
}

// Payload is the body of POST /v1/counts (schema 1).
type Payload struct {
	Schema    int            `json:"schema"`
	InstallID string         `json:"install_id"`
	Day       string         `json:"day"`
	Version   string         `json:"version,omitempty"`
	OS        string         `json:"os"`
	Arch      string         `json:"arch"`
	Screens   map[string]int `json:"screens"`
	Actions   map[string]int `json:"actions"`
	Theme     string         `json:"theme,omitempty"`
}

// clean keeps valid keys (at most 64, in name order) with values in range.
func clean(in map[string]int, valid func(string) bool) map[string]int {
	keys := make([]string, 0, len(in))
	for k := range in {
		if valid(k) {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	if len(keys) > maxKeys {
		keys = keys[:maxKeys]
	}
	out := make(map[string]int, len(keys))
	for _, k := range keys {
		out[k] = max(0, min(in[k], maxValue))
	}
	return out
}

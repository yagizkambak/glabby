package telemetry

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/fsutil"
)

// Counts are one day's counters. Version and Theme are fixed when the day
// starts, so a later upgrade does not relabel earlier counts.
type Counts struct {
	Version string         `json:"version,omitempty"`
	Theme   string         `json:"theme,omitempty"`
	Screens map[string]int `json:"screens,omitempty"`
	Actions map[string]int `json:"actions,omitempty"`
}

// Data is everything persisted: counts per local calendar day (YYYY-MM-DD)
// and the generation they belong to. The generation is a random token that
// changes on every reset and every on/off choice; counts are merged only into
// the generation they were counted under (generation.go). 0 means "none": a
// missing file, a file from a glabby without generations, or one an older
// glabby rewrote. It never matches anything, so it can neither be adopted nor
// brought back by deleting the file.
type Data struct {
	Gen  uint64             `json:"gen,omitempty"`
	Days map[string]*Counts `json:"days"`
}

// Store persists Data between runs and between instances.
type Store interface {
	Load() (Data, error)
	// Update runs fn on the current data under an exclusive lock and saves the
	// result, so concurrent instances cannot lose each other's changes.
	Update(fn func(*Data)) error
	// UpdateWithin is Update that gives up when the lock is not free in wait.
	UpdateWithin(wait time.Duration, fn func(*Data)) error
	// Clear is Bump(nil) unless the store was never used (no file and no
	// lock): turning telemetry off on a machine that never counted creates
	// nothing. The caller that turns it on from off or unset bumps, so counts
	// an instance made while it was off cannot survive an off/on cycle.
	Clear() error
	// Bump starts a new generation with no counts: whatever any instance
	// holds from before is dead. after runs under the same lock once the new
	// generation is written (a reset replaces the install id there), so no
	// instance sees the new id with old counts. It creates the file even when
	// there was none: an instance that has not saved yet must not be able to
	// land counts of an earlier choice in it afterwards.
	Bump(after func() error) error
}

// lockWait is how long a normal save waits for another instance.
const lockWait = 5 * time.Second

// maxStoreFile bounds what is read back from the state file.
const maxStoreFile = 256 << 10

// FileStore keeps Data in one JSON file, guarded by <file>.lock.
type FileStore struct {
	path  string
	wait  time.Duration                                          // lock deadline of Update, Clear and Bump
	write func(path string, data []byte, perm os.FileMode) error // fsutil.WriteFileAtomic; tests inject failures
}

// NewFileStore returns a store backed by path (the app's state directory).
func NewFileStore(path string) *FileStore {
	return &FileStore{path: path, wait: lockWait, write: fsutil.WriteFileAtomic}
}

// SetWait sets how long Update, Clear and Bump wait for the lock.
func (f *FileStore) SetWait(d time.Duration) *FileStore { f.wait = d; return f }

// Path is the state file, for `telemetry show`.
func (f *FileStore) Path() string { return f.path }

// Load reads the file. A missing file is empty data. Anything that is not a
// regular file (a FIFO would hang the open, a symlink may point anywhere) and
// a malformed file are errors; the caller starts fresh.
func (f *FileStore) Load() (Data, error) {
	fi, err := os.Lstat(f.path)
	if errors.Is(err, os.ErrNotExist) {
		return Data{}, nil
	}
	if err != nil {
		return Data{}, fmt.Errorf("telemetry state: %w", err)
	}
	if !fi.Mode().IsRegular() {
		return Data{}, errors.New("telemetry state is not a regular file")
	}
	file, err := os.Open(f.path)
	if err != nil {
		return Data{}, fmt.Errorf("telemetry state: %w", err)
	}
	defer func() { _ = file.Close() }()
	raw, err := io.ReadAll(io.LimitReader(file, maxStoreFile+1))
	if err != nil {
		return Data{}, fmt.Errorf("telemetry state: %w", err)
	}
	if len(raw) > maxStoreFile {
		return Data{}, errors.New("telemetry state is too large")
	}
	return decode(raw)
}

// decode parses the bytes of a state file.
func decode(raw []byte) (Data, error) {
	var d Data
	if err := json.Unmarshal(raw, &d); err != nil {
		return Data{}, errors.New("telemetry state is not valid JSON")
	}
	if d.Gen == genUnknown { // reserved for "could not read"; a file may not claim it
		return Data{}, errors.New("telemetry state has a reserved generation")
	}
	d.sanitize()
	return d, nil
}

// maxStoredDays bounds how many days a loaded file may carry.
const maxStoredDays = 400

// sanitize drops what the file cannot legitimately hold (null days, keys that
// are not dates, an endless list of days) and clamps the numbers, so nothing
// downstream has to trust the file.
func (d *Data) sanitize() {
	days := make([]string, 0, len(d.Days))
	for day, k := range d.Days {
		if _, err := time.Parse(dayLayout, day); err != nil || k == nil {
			delete(d.Days, day)
			continue
		}
		days = append(days, day)
	}
	sort.Strings(days)
	for _, day := range days[:max(0, len(days)-maxStoredDays)] {
		delete(d.Days, day)
	}
	for _, k := range d.Days {
		k.Screens = clean(k.Screens, keyPattern.MatchString)
		k.Actions = clean(k.Actions, func(s string) bool { return knownActions[s] })
	}
}

// Update is the locked read-modify-write. An unreadable file, or one without a
// generation, is replaced (its counts are dropped) and gets a generation
// nobody holds, so every counter drops what it carries rather than guess.
func (f *FileStore) Update(fn func(*Data)) error { return f.UpdateWithin(f.wait, fn) }

// UpdateWithin is Update with its own lock deadline.
func (f *FileStore) UpdateWithin(wait time.Duration, fn func(*Data)) error {
	return f.locked(wait, func() error {
		d, err := f.Load()
		if err != nil || d.Gen == 0 { // unreadable or none: a generation nobody holds
			if d, err = fresh(); err != nil {
				return err
			}
		}
		if d.Days == nil {
			d.Days = map[string]*Counts{}
		}
		fn(&d)
		return f.save(d)
	})
}

// Clear is Store.Clear. A lock file alone means another instance has used the
// store, so it may be writing its first file right now: go through the lock.
func (f *FileStore) Clear() error {
	_, errFile := os.Lstat(f.path)
	_, errLock := os.Lstat(f.path + ".lock")
	if errors.Is(errFile, os.ErrNotExist) && errors.Is(errLock, os.ErrNotExist) {
		return nil
	}
	return f.Bump(nil)
}

// Bump is Store.Bump.
func (f *FileStore) Bump(after func() error) error {
	return f.locked(f.wait, func() error {
		d, err := fresh()
		if err != nil {
			return err
		}
		if err := f.save(d); err != nil {
			return err
		}
		if after != nil {
			return after()
		}
		return nil
	})
}

// fresh is empty data in a new generation.
func fresh() (Data, error) {
	g, err := newGen()
	return Data{Gen: g, Days: map[string]*Counts{}}, err
}

func (f *FileStore) locked(wait time.Duration, fn func() error) error {
	unlock, err := fsutil.LockWithin(f.path+".lock", wait)
	if err != nil {
		return fmt.Errorf("telemetry state: %w", err)
	}
	defer unlock()
	return fn()
}

func (f *FileStore) save(d Data) error {
	raw, err := json.Marshal(d)
	if err != nil {
		return fmt.Errorf("telemetry state: %w", err)
	}
	if err := f.write(f.path, raw, 0o600); err != nil {
		return fmt.Errorf("telemetry state: %w", err)
	}
	return nil
}

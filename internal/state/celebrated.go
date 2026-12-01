package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/app"
	"gitlab.com/yagizkambak/glabby/internal/fsutil"
)

const dayLayout = "2006-01-02"

// Celebrated remembers the local day of the last December celebration, so it
// plays once per day across restarts. The file is read once, at construction.
type Celebrated struct {
	path       string
	mu         sync.Mutex
	day        string
	unreadable bool
	repair     bool // empty or malformed: claim today and rewrite
}

type celebratedFile struct {
	Day string `json:"day"`
}

// DefaultCelebrated returns the tracker backed by
// $XDG_STATE_HOME/<app>/celebrated.json (beside recent.json).
func DefaultCelebrated() (*Celebrated, error) {
	base := os.Getenv("XDG_STATE_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("resolve home dir: %w", err)
		}
		base = filepath.Join(home, ".local", "state")
	}
	return NewCelebrated(filepath.Join(base, app.Name, "celebrated.json")), nil
}

// maxCelebratedFile bounds what is read: the file holds one short date.
const maxCelebratedFile = 4 << 10

// NewCelebrated reads path (a regular file, at most 4 KiB). A missing file is
// a fresh start. An empty or malformed one counts as claimed today and is
// rewritten by the first FirstToday, so the next day works again. Anything we
// cannot read (permissions, a symlink, a FIFO) makes FirstToday false for good:
// silence, not repetition.
func NewCelebrated(path string) *Celebrated {
	c := &Celebrated{path: path}
	fi, err := os.Lstat(path) //nolint:gosec // the app's own state file
	switch {
	case errors.Is(err, os.ErrNotExist):
		return c
	case err != nil || !fi.Mode().IsRegular():
		c.unreadable = true
		return c
	}
	f, err := os.Open(path) //nolint:gosec // the app's own state file
	if err != nil {
		c.unreadable = true
		return c
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxCelebratedFile))
	if err != nil {
		c.unreadable = true
		return c
	}
	var cf celebratedFile
	if json.Unmarshal(data, &cf) != nil || cf.Day == "" {
		c.repair = true
	}
	c.day = cf.Day
	return c
}

// FirstToday reports whether no celebration was recorded for now's calendar
// day, and records it. It is false when the file was unreadable, and for the
// first call after an empty or malformed file (which it rewrites). A failed
// write is ignored: the day is still remembered for this run.
func (c *Celebrated) FirstToday(now time.Time) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	day := now.Format(dayLayout)
	if c.unreadable || (c.day == day && !c.repair) {
		return false
	}
	first := !c.repair
	c.day, c.repair = day, false
	if data, err := json.Marshal(celebratedFile{Day: day}); err == nil {
		if fsutil.TightenDir(filepath.Dir(c.path)) == nil {
			_ = fsutil.WriteFileAtomic(c.path, data, 0o600)
		}
	}
	return first
}

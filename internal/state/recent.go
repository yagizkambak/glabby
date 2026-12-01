// Package state persists small pieces of UI state (recently used projects).
package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"gitlab.com/yagizkambak/glabby/internal/app"
	"gitlab.com/yagizkambak/glabby/internal/fsutil"
)

const defaultMax = 10

// Recent stores the most recently used projects per context in a JSON file.
// A zero Path disables persistence (List is empty, Add does nothing).
type Recent struct {
	Path string
	Max  int
}

// DefaultRecent returns $XDG_STATE_HOME/<app>/recent.json, falling back to ~/.local/state.
func DefaultRecent() (Recent, error) {
	base := os.Getenv("XDG_STATE_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return Recent{}, fmt.Errorf("resolve home dir: %w", err)
		}
		base = filepath.Join(home, ".local", "state")
	}
	return Recent{Path: filepath.Join(base, app.Name, "recent.json"), Max: defaultMax}, nil
}

func (r Recent) limit() int {
	if r.Max <= 0 {
		return defaultMax
	}
	return r.Max
}

func (r Recent) read() (map[string][]string, error) {
	data, err := fsutil.ReadRegular(r.Path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string][]string{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read recent projects: %w", err)
	}
	m := map[string][]string{}
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("parse %s: %w", r.Path, err)
	}
	return m, nil
}

// List returns the context's projects, most recent first; a missing file is empty.
func (r Recent) List(context string) ([]string, error) {
	if r.Path == "" {
		return nil, nil
	}
	m, err := r.read()
	if err != nil {
		return nil, err
	}
	return m[context], nil
}

// Add records project as the most recent one of context (deduplicated, capped at Max).
func (r Recent) Add(context, project string) error {
	if r.Path == "" || project == "" {
		return nil
	}
	m, err := r.read()
	if err != nil {
		return err
	}
	list := slices.DeleteFunc(slices.Clone(m[context]), func(p string) bool { return p == project })
	list = append([]string{project}, list...)
	if len(list) > r.limit() {
		list = list[:r.limit()]
	}
	m[context] = list
	return r.write(m)
}

func (r Recent) write(m map[string][]string) error {
	data, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("encode recent projects: %w", err)
	}
	if err := fsutil.TightenDir(filepath.Dir(r.Path)); err != nil { // app-owned
		return fmt.Errorf("save recent projects: %w", err)
	}
	if err := fsutil.WriteFileAtomic(r.Path, data, 0o600); err != nil {
		return fmt.Errorf("save recent projects: %w", err)
	}
	return nil
}

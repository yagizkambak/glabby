// Package fsutil holds small file helpers shared by the config and state stores.
package fsutil

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const lockRetry = 20 * time.Millisecond

var lockTimeout = 5 * time.Second

// wrap formats "<op> <base name>: <reason>". The OS error is reduced to its
// reason so a long path never precedes it (errors.Is still works).
func wrap(op, path string, err error) error {
	var pe *os.PathError
	var le *os.LinkError
	switch {
	case errors.As(err, &pe):
		err = pe.Err
	case errors.As(err, &le):
		err = le.Err
	}
	return fmt.Errorf("%s %s: %w", op, filepath.Base(path), err)
}

// TightenDir chmods an existing directory to 0700. Call it only for
// directories the app owns, never for a user-chosen one. A missing directory
// is left for WriteFileAtomic to create.
func TightenDir(dir string) error {
	if _, err := os.Lstat(dir); err != nil {
		return nil //nolint:nilerr // nothing to tighten
	}
	if err := os.Chmod(dir, 0o700); err != nil { //nolint:gosec // a directory needs the x bit
		return wrap("chmod", dir, err)
	}
	return nil
}

// ensureDir creates dir with mode 0700. A directory that already exists is
// left alone: it may be the user's own ($HOME, /tmp).
func ensureDir(dir string) error {
	if _, err := os.Lstat(dir); err == nil {
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return wrap("create dir", dir, err)
	}
	if err := os.Chmod(dir, 0o700); err != nil { //nolint:gosec // a directory needs the x bit; beats a permissive umask
		return wrap("chmod dir", dir, err)
	}
	return nil
}

// WriteFileAtomic writes data to path through a temp file in the same
// directory (Sync, Chmod, Rename). A missing directory is created with 0700;
// an existing one is never chmod-ed. The directory Sync is best effort.
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := ensureDir(dir); err != nil {
		return err
	}
	return replaceFile(path, dir, data, perm)
}

// replaceFile writes data to a temp file in dir and renames it over path. dir
// must exist; it is never created or chmod-ed here.
func replaceFile(path, dir string, data []byte, perm os.FileMode) error {
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return wrap("create temp file", path, err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return wrap("chmod temp file", path, err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return wrap("write", path, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return wrap("sync", path, err)
	}
	if err := tmp.Close(); err != nil {
		return wrap("close", path, err)
	}
	if err := renameFile(tmp.Name(), path); err != nil {
		return wrap("replace", path, err)
	}
	if d, err := os.Open(dir); err == nil { // best effort; unsupported on Windows
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

// Lock takes an exclusive OS file lock (flock on Unix, LockFileEx on Windows)
// on path, creating it with mode 0600 when missing. Contention is retried
// every 20ms until the deadline; any other error returns at once. The lock is
// released by the OS if the process dies, so the file is never deleted and
// there is no stale-lock handling. The returned function unlocks and closes.
func Lock(path string) (unlock func(), err error) { return LockWithin(path, lockTimeout) }

// LockWithin is Lock with its own contention deadline.
func LockWithin(path string, timeout time.Duration) (unlock func(), err error) {
	if err := ensureDir(filepath.Dir(path)); err != nil {
		return nil, err
	}
	f, err := openLockFile(path)
	if err != nil {
		return nil, wrap("open lock file", path, err)
	}
	deadline := time.Now().Add(timeout)
	for {
		contended, err := tryLock(f)
		if err != nil {
			_ = f.Close()
			return nil, wrap("lock", path, err)
		}
		if !contended {
			return func() { unlockFile(f); _ = f.Close() }, nil
		}
		if !time.Now().Before(deadline) {
			_ = f.Close()
			return nil, fmt.Errorf("locked by another instance (%s)", filepath.Base(path))
		}
		time.Sleep(lockRetry)
	}
}

// Tilde shows the home directory at the start of p as ~.
func Tilde(p string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	home = filepath.Clean(home)
	if p == home {
		return "~"
	}
	if rest, ok := strings.CutPrefix(p, home+string(os.PathSeparator)); ok {
		return filepath.Join("~", rest)
	}
	return p
}

//go:build windows

package cli

import (
	"errors"
	"fmt"
	"os"
)

// openDebugLogInDir checks that dir is a non-symlink directory, tightens its
// mode, and opens debug.log inside an os.Root so symlinks and reparse points
// cannot escape dir. A link that stays inside dir is followed.
func openDebugLogInDir(dir string) (*os.File, error) {
	fi, err := os.Lstat(dir) //nolint:gosec // the user's own state dir
	if err != nil {
		return nil, fmt.Errorf("stat log dir: %w", err)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("log dir must not be a symlink")
	}
	if !fi.IsDir() {
		return nil, errors.New("log dir is not a directory")
	}
	if err := os.Chmod(dir, 0o700); err != nil { //nolint:gosec // a directory needs the x bit
		return nil, fmt.Errorf("chmod log dir: %w", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open log dir: %w", err)
	}
	defer func() { _ = root.Close() }()
	f, err := root.OpenFile("debug.log", os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open debug log: %w", err)
	}
	return f, nil
}

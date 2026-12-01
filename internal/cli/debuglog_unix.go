//go:build unix

package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"golang.org/x/sys/unix"
)

// openDebugLogInDir opens dir without following symlinks, tightens its mode on
// the directory fd, and opens debug.log relative to that fd with O_NOFOLLOW
// and O_NONBLOCK (so a pre-existing FIFO fails immediately instead of blocking).
// A hard-linked debug.log is refused, since it may alias another file.
func openDebugLogInDir(dir string) (*os.File, error) {
	dirFile, err := os.OpenFile(dir, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, fmt.Errorf("open log dir: %w", err)
	}
	defer func() { _ = dirFile.Close() }()
	if err := dirFile.Chmod(0o700); err != nil {
		return nil, fmt.Errorf("chmod log dir: %w", err)
	}
	flags := unix.O_CREAT | unix.O_WRONLY | unix.O_APPEND | unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_NONBLOCK
	fd, err := unix.Openat(int(dirFile.Fd()), "debug.log", flags, 0o600)
	runtime.KeepAlive(dirFile)
	if err != nil {
		return nil, fmt.Errorf("open debug log: %w", err)
	}
	if err := checkDebugLogFd(fd); err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	return os.NewFile(uintptr(fd), filepath.Join(dir, "debug.log")), nil
}

// checkDebugLogFd refuses a hard-linked file and clears O_NONBLOCK, which was
// only needed for the open itself.
func checkDebugLogFd(fd int) error {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return fmt.Errorf("stat debug log: %w", err)
	}
	if st.Nlink > 1 {
		return errors.New("debug log must not be a hard link")
	}
	if err := unix.SetNonblock(fd, false); err != nil {
		return fmt.Errorf("debug log: %w", err)
	}
	return nil
}

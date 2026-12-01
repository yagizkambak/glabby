//go:build unix

package fsutil

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// openTimeout bounds how long an open that fails with EAGAIN is retried.
const openTimeout = 2 * time.Second

// openRegular opens path without blocking (a FIFO opens at once instead of
// waiting for a writer), checks the type of the open descriptor and then
// clears O_NONBLOCK, which the reads do not want.
func openRegular(path string) (*os.File, error) {
	f, err := openRetrying(path, openTimeout, openNonblock)
	if err != nil {
		return nil, err
	}
	if f, err = checkRegular(f); err != nil {
		return nil, err
	}
	if err := clearNonblock(f); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

func openNonblock(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC|unix.O_NOCTTY, 0)
}

// clearNonblock clears O_NONBLOCK on f's descriptor. It goes through
// SyscallConn because File.Fd would clear the flag itself.
func clearNonblock(f *os.File) error {
	rc, err := f.SyscallConn()
	if err != nil {
		return err
	}
	var serr error
	if err := rc.Control(func(fd uintptr) { serr = unix.SetNonblock(int(fd), false) }); err != nil {
		return err
	}
	return serr
}

// openRetrying calls open until it stops failing with EAGAIN/EWOULDBLOCK (a
// file another process holds a write lease on, as Samba or an NFS server do:
// the open waits for the lease break) or timeout passes.
func openRetrying(path string, timeout time.Duration, open func(string) (*os.File, error)) (*os.File, error) {
	deadline := time.Now().Add(timeout)
	for {
		f, err := open(path)
		if err == nil || !errors.Is(err, unix.EAGAIN) || !time.Now().Before(deadline) {
			return f, err
		}
		time.Sleep(lockRetry)
	}
}

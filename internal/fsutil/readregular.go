package fsutil

import (
	"errors"
	"io"
	"os"
)

// MaxReadSize is the most ReadRegular reads: config, glab's config and the
// recent list are a few KiB, so 1 MiB is generous and a huge or sparse file
// cannot fill the memory.
const MaxReadSize = 1 << 20

// ErrTooLarge means the file is longer than MaxReadSize. It is never read
// partly.
var ErrTooLarge = errors.New("file is too large")

// ReadRegular reads the file at path, following symlinks, but only when it is a
// regular file. A FIFO, device, socket or directory (also behind a link) is
// refused with an error that matches ErrNotRegular, and is never read: a FIFO
// would block the caller forever and /dev/zero would never end. A missing file
// or a dangling link keeps errors.Is(err, os.ErrNotExist).
//
// The type is checked before the open, so a device whose open has side effects
// is not opened, and again on the open descriptor, so a file swapped for a FIFO
// in between cannot hang the read. A file longer than MaxReadSize is refused
// with ErrTooLarge, never truncated. The error carries the file's base name and
// the reason, never its content.
func ReadRegular(path string) ([]byte, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, wrap("read", path, err)
	}
	if !fi.Mode().IsRegular() {
		return nil, wrap("read", path, ErrNotRegular)
	}
	f, err := openRegular(path)
	if err != nil {
		return nil, wrap("read", path, err)
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, MaxReadSize+1))
	if err != nil {
		return nil, wrap("read", path, err)
	}
	if len(data) > MaxReadSize {
		return nil, wrap("read", path, ErrTooLarge)
	}
	return data, nil
}

// checkRegular closes f and returns ErrNotRegular unless the open descriptor f
// is a regular file.
func checkRegular(f *os.File) (*os.File, error) {
	fi, err := f.Stat()
	if err == nil && !fi.Mode().IsRegular() {
		err = ErrNotRegular
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

// Reason is the innermost error of err, without the "read <name>:" prefix or
// the path of an OS error: "permission denied", "not a regular file",
// "too many levels of symbolic links". A caller that wants to keep
// errors.Is working wraps the whole error and shows only the reason.
func Reason(err error) error {
	for {
		next := errors.Unwrap(err)
		if next == nil {
			return err
		}
		err = next
	}
}

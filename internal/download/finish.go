package download

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"runtime"
	"syscall"
)

var errChanged = errors.New("file changed while saving")

// ownFile is nil when name in root is still the file fi describes. A missing
// file counts as changed; any other failure to look says so.
func ownFile(root *os.Root, name string, fi os.FileInfo) error {
	cur, err := root.Lstat(name)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return errChanged
	case err != nil:
		return fmt.Errorf("check file: %w", bare(err))
	case !os.SameFile(fi, cur):
		return errChanged
	}
	return nil
}

// removeOwn removes name only while it is still the file fi describes; a file
// someone else put there is never touched. The window between the check and
// the removal cannot be closed with the available calls and is accepted.
func (m *Manager) removeOwn(root *os.Root, name string, fi os.FileInfo) error {
	if err := ownFile(root, name, fi); err != nil {
		if errors.Is(err, errChanged) {
			return nil
		}
		return err
	}
	if err := m.remove(root, name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove file: %w", bare(err))
	}
	return nil
}

// finish publishes part under its final name and returns that name. The
// caller still holds the .part open, so its identity fi cannot be reused. A
// hard link fails with fs.ErrExist instead of replacing a file. Where linking
// is unsupported, renameFinish claims the name first. Names run from the
// planned start index to maxSuffix, one series for both ways.
func (m *Manager) finish(root *os.Root, part string, f *os.File, fi os.FileInfo, tg target) (string, error) {
	if err := ownFile(root, part, fi); err != nil {
		return "", err
	}
	for i := tg.start; i <= maxSuffix; i++ {
		final := suffixed(tg.base, tg.ext, i)
		err := m.link(root, part, final)
		switch {
		case err == nil:
			if cerr := ownFile(root, final, fi); cerr != nil {
				return "", cerr // the link may point at a swapped file (or the file system gives each path its own inode): leave both names
			}
			// If this fails the deferred cleanup retries once; then the .part stays.
			_ = m.removeOwn(root, part, fi)
			return final, nil
		case errors.Is(err, fs.ErrExist):
		case linkUnsupported(err):
			return m.renameFinish(root, part, f, fi, tg, i)
		default:
			return "", fmt.Errorf("link file: %w", bare(err))
		}
	}
	return "", errNoFree
}

// linkUnsupported is true for the errors of a file system without hard links.
func linkUnsupported(err error) bool {
	if errors.Is(err, errors.ErrUnsupported) {
		return true
	}
	for _, e := range []error{syscall.EPERM, syscall.ENOTSUP, syscall.EOPNOTSUPP, syscall.ENOSYS, syscall.EMLINK, syscall.EXDEV} {
		if errors.Is(err, e) {
			return true
		}
	}
	var no syscall.Errno
	// Windows: ERROR_INVALID_FUNCTION (1) and ERROR_NOT_SUPPORTED (50), as FAT answers.
	return runtime.GOOS == "windows" && errors.As(err, &no) && (no == 1 || no == 50)
}

// renameFinish is the fallback without hard links. It claims final with
// O_EXCL, re-checks the .part and renames over its own placeholder, so no
// file that appeared meanwhile is replaced.
func (m *Manager) renameFinish(root *os.Root, part string, f *os.File, fi os.FileInfo, tg target, from int) (string, error) {
	for i := from; i <= maxSuffix; i++ {
		final := suffixed(tg.base, tg.ext, i)
		claim, err := root.OpenFile(final, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("create file: %w", bare(err))
		}
		cfi, serr := claim.Stat()
		_ = claim.Close()
		if serr != nil { // no identity to check a removal against: leave the empty placeholder
			return "", fmt.Errorf("create file: %w", bare(serr))
		}
		if err := m.moveOver(root, part, final, f, fi); err != nil {
			_ = m.removeOwn(root, final, cfi)
			return "", err
		}
		return final, nil
	}
	return "", errNoFree
}

// moveOver renames part to final, which holds our placeholder, and checks
// that the result is the file we wrote: f is asked again, because a FAT file's
// ID follows its directory entry. Windows lets Go rename open files.
func (m *Manager) moveOver(root *os.Root, part, final string, f *os.File, fi os.FileInfo) error {
	if err := ownFile(root, part, fi); err != nil {
		return err
	}
	if err := root.Rename(part, final); err != nil {
		return fmt.Errorf("rename file: %w", bare(err))
	}
	moved, err := f.Stat()
	if err != nil {
		return fmt.Errorf("check file: %w", bare(err))
	}
	return ownFile(root, final, moved)
}

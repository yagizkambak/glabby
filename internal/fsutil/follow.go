package fsutil

import (
	"errors"
	"os"
	"path/filepath"
)

// maxLinkHops bounds a chain of symlinks; more is treated as a loop.
const maxLinkHops = 40

// Errors of ResolveLink and ReadRegular.
var (
	// ErrLinkLoop means the symlink chain does not end (or is longer than 40).
	ErrLinkLoop = errors.New("symlink loop")
	// ErrNotRegular means the link target exists but is not a regular file
	// (a directory, FIFO, device or socket).
	ErrNotRegular = errors.New("not a regular file")
	// ErrNoTargetDir means a dangling link points into a directory that does
	// not exist; it is never created because it is not the app's own.
	ErrNoTargetDir = errors.New("target directory does not exist")
)

// Target is the file behind a path that may be a symlink.
type Target struct {
	path   string
	linked bool
}

// ResolveLink returns the file behind path, which the user may have symlinked
// into a dotfiles repository: the final target of a symlink chain, or path
// itself when it is not a link. Relative links resolve against the directory of
// the link that holds them. A dangling link is fine when the directory of its
// target exists; a loop, a target that is not a regular file or a missing
// target directory is an error.
//
// A caller that loads and then saves resolves once and uses the result for
// both, so a link that changes in between cannot redirect the save. Directories
// on the way are resolved again by the OS, and nobody checks who owns them: a
// config linked into a directory another user can write is theirs to redirect.
// A lock on path does not cover writers that use the target path directly.
func ResolveLink(path string) (Target, error) {
	target, linked, err := resolveLink(path)
	if err != nil {
		return Target{}, wrap("resolve link", path, err)
	}
	return Target{target, linked}, nil
}

// Path is the resolved file.
func (t Target) Path() string { return t.path }

// WriteFile replaces the resolved file atomically, with a temp file in its own
// directory, which is never created or chmod-ed for a link target. It follows
// no link: one that was put in the file's place meanwhile is replaced. A path
// that was not a link is written exactly like WriteFileAtomic.
func (t Target) WriteFile(data []byte, perm os.FileMode) error {
	if t.linked {
		return replaceFile(t.path, dirOf(t.path), data, perm)
	}
	return WriteFileAtomic(t.path, data, perm)
}

// resolveLink follows path while it is a symlink. linked is false when path
// itself is not a link. Paths are joined without cleaning, because ".." next
// to a symlinked directory must be resolved by the OS, not lexically.
func resolveLink(path string) (target string, linked bool, err error) {
	cur := path
	// maxLinkHops links need maxLinkHops+1 lookups: the last one finds the file.
	for range maxLinkHops + 1 {
		fi, err := os.Lstat(cur)
		switch {
		case errors.Is(err, os.ErrNotExist):
			if cur == path {
				return path, false, nil
			}
			return cur, true, checkDir(dirOf(cur))
		case err != nil:
			return "", false, err
		case fi.Mode()&os.ModeSymlink != 0:
			next, err := os.Readlink(cur)
			if err != nil {
				return "", false, err
			}
			cur = joinLink(dirOf(cur), next, filepath.VolumeName(cur), filepath.IsAbs(next))
		case cur == path:
			return path, false, nil
		case fi.Mode().IsRegular():
			return cur, true, nil
		default:
			return "", false, ErrNotRegular
		}
	}
	return "", false, ErrLinkLoop
}

// joinLink is the path a link in dir points to; abs is filepath.IsAbs(next). A
// target that starts with a separator but has no volume (Windows "\dir\file",
// not absolute there) lives on the volume of the link; nothing is cleaned, see
// resolveLink.
func joinLink(dir, next, vol string, abs bool) string {
	switch {
	case abs:
		return next
	case len(next) > 0 && os.IsPathSeparator(next[0]):
		return vol + next
	}
	return dir + string(os.PathSeparator) + next
}

func checkDir(dir string) error {
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return ErrNoTargetDir
	}
	return nil
}

// dirOf is filepath.Dir without the lexical cleaning.
func dirOf(p string) string {
	for i := len(p) - 1; i >= 0; i-- {
		if os.IsPathSeparator(p[i]) {
			if i == 0 {
				return p[:1]
			}
			return p[:i]
		}
	}
	return "."
}

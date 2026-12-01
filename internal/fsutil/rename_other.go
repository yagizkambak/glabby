//go:build !windows

package fsutil

import "os"

func renameFile(from, to string) error { return os.Rename(from, to) }

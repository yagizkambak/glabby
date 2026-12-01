//go:build windows

package fsutil

import "os"

// openRegular opens path and checks the type of the open handle.
func openRegular(path string) (*os.File, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	return checkRegular(f)
}

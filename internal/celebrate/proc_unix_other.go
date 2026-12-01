//go:build !windows && !linux

package celebrate

import "syscall"

// dieWithParent has no counterpart here: Close stops the helper.
func dieWithParent(*syscall.SysProcAttr) {}

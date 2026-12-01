//go:build windows

package celebrate

import (
	"os/exec"
	"syscall"
)

const createNoWindow = 0x08000000

// isolate keeps the helper off our console: it must not change its title or
// mode. Killing the one process is enough, the sound plays inside it.
func isolate(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
}

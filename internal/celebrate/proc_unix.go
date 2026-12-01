//go:build !windows

package celebrate

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// isolate puts the helper in its own process group and kills the whole group
// on cancel, so a player that forks is stopped too.
func isolate(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	dieWithParent(cmd.SysProcAttr)
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
}

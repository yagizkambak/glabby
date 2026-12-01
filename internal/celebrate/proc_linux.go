package celebrate

import "syscall"

// dieWithParent kills the helper when we exit without Close.
func dieWithParent(attr *syscall.SysProcAttr) { attr.Pdeathsig = syscall.SIGKILL }

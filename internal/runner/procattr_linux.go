package runner

import (
	"os/exec"
	"syscall"
)

// dieWithParent has the kernel kill cmd when the runner dies, even by
// kill -9. SIGKILL also ends a frozen process.
func dieWithParent(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
}

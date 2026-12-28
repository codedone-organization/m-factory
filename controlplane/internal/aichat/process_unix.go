//go:build darwin || linux

package aichat

import (
	"os/exec"
	"syscall"
)

// configureProcess puts the agent in its own process group and stops the
// whole group when the answer is cancelled, so the commands it started end too.
func configureProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}

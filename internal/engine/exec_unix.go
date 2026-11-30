//go:build !windows
// +build !windows

package engine

import (
	osexec "os/exec"
	"syscall"
	"time"
)

func configureExecProcessGroup(cmd *osexec.Cmd, killGroup func()) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = 1 * time.Second
	cmd.Cancel = func() error {
		killGroup()
		return nil
	}
}

func killExecProcessGroup(cmd *osexec.Cmd) error {
	if cmd == nil || cmd.Process == nil || cmd.Process.Pid <= 0 {
		return nil
	}
	// Negative PID targets the entire process group created by Setpgid: true.
	return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}

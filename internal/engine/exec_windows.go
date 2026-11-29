//go:build windows
// +build windows

package engine

import (
	osexec "os/exec"
	"syscall"
	"time"
)

func configureExecProcessGroup(cmd *osexec.Cmd, killGroup func()) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
	cmd.WaitDelay = 1 * time.Second
	cmd.Cancel = func() error {
		killGroup()
		return nil
	}
}

func killExecProcessGroup(cmd *osexec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	return cmd.Process.Kill()
}

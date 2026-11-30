//go:build windows
// +build windows

package engine

import (
	osexec "os/exec"
	"strconv"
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
	if cmd == nil || cmd.Process == nil || cmd.Process.Pid <= 0 {
		return nil
	}
	// Terminate the entire process tree so grandchild processes do not survive timeouts.
	// #nosec G204 -- PID is an integer from the spawned child process.
	if err := osexec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid)).Run(); err == nil {
		return nil
	}
	return cmd.Process.Kill()
}

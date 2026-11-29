//go:build !windows

package runner

import (
	"os/exec"
	"syscall"
	"time"
)

// We start claude in its own process group, so that on Stop we kill
// the child processes too (bash commands launched by the agent), not only claude.
func setProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
	}
	// if it does not exit within 5s after SIGTERM, Go sends SIGKILL
	cmd.WaitDelay = 5 * time.Second
}

// endAfterResult stops claude after the result with SIGKILL on its group: commands started in the background by the agent have
// their own group (we do not touch them, a dev server stays up), and claude no longer gets to stop them.
func endAfterResult(cmd *exec.Cmd) {
	if cmd.Process != nil {
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}

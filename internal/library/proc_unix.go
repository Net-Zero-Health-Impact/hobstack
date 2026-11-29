//go:build !windows

package library

import (
	"os/exec"
	"syscall"
	"time"
)

// The MCP server starts in its own process group, so that on timeout we kill its children too.
func setProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return killTree(cmd) }
	cmd.WaitDelay = time.Second
}

// killTree kills the whole process group (SIGKILL).
func killTree(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}

// hardLinked: a file with several names can be a hardlink to a file outside the folder.
func hardLinked(fi interface{ Sys() any }) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && st.Nlink > 1
}

// oNonblock: on open we do not block on a FIFO.
const oNonblock = syscall.O_NONBLOCK

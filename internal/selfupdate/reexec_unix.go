//go:build !windows

package selfupdate

import (
	"os"
	"syscall"
)

// Reexec replaces the current process with the exe binary (same PID, same log).
// Called after the app has closed the port and the database.
func Reexec(exe string, args []string) error {
	return syscall.Exec(exe, append([]string{exe}, args...), os.Environ())
}

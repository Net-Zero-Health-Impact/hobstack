//go:build windows

package selfupdate

import (
	"os"
	"os/exec"
)

// Reexec: on Windows there is no exec, so we start the new binary as a separate process and exit.
func Reexec(exe string, args []string) error {
	cmd := exec.Command(exe, args...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	os.Exit(0)
	return nil
}

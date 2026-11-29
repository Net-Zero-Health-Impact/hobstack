//go:build !darwin && !windows

package picker

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
)

// Available: on Linux and others we need zenity installed.
func Available() bool {
	_, err := exec.LookPath("zenity")
	return err == nil
}

// Pick opens the zenity dialog. Exit code 1 = canceled.
func Pick(ctx context.Context) (string, error) {
	if !Available() {
		return "", ErrUnsupported
	}
	cmd := exec.CommandContext(ctx, "zenity", "--file-selection", "--directory",
		"--title=Choose the project folder")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return "", ErrCanceled
	}
	return parseResult(stdout.String(), stderr.String(), err)
}

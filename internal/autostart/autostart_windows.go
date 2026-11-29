//go:build windows

package autostart

import (
	"errors"
	"os/exec"
	"strings"
	"syscall"
)

const runKey = `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`

// Supported: on Windows it always works.
func Supported() bool { return true }

func reg(args ...string) (string, error) {
	cmd := exec.Command("reg", args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// Enabled says whether HobStack starts at login (the value exists in Run).
func Enabled(_, _ string) bool {
	_, err := reg("query", runKey, "/v", Label)
	return err == nil
}

// Enable writes the value in Run: "<exe>" start --no-open.
func Enable(_, exe, _ string) error {
	value := `"` + exe + `" ` + strings.Join(Args, " ")
	if out, err := reg("add", runKey, "/v", Label, "/t", "REG_SZ", "/d", value, "/f"); err != nil {
		return errors.New("writing the Run key failed: " + strings.TrimSpace(out))
	}
	return nil
}

// command: the command from Run ("" if missing).
func command(string) string {
	out, err := reg("query", runKey, "/v", Label)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(out, "\n") {
		if _, v, ok := strings.Cut(line, "REG_SZ"); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// Disable deletes the value from Run (no error if it does not exist).
func Disable(_, _ string) error {
	if !Enabled("", "") {
		return nil
	}
	if out, err := reg("delete", runKey, "/v", Label, "/f"); err != nil {
		return errors.New("removing the Run key failed: " + strings.TrimSpace(out))
	}
	return nil
}

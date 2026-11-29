// Package picker opens the system's native dialog to choose a folder.
// The implementations differ on each OS (see picker_*.go).
package picker

import (
	"errors"
	"fmt"
	"strings"
)

var (
	// ErrCanceled: the user closed the dialog without choosing anything.
	ErrCanceled = errors.New("canceled")
	// ErrUnsupported: no dialog is available on this system.
	ErrUnsupported = errors.New("the folder picker is not available on this system")
)

// errAutomationDenied: the user refused the Automation permission on macOS.
var errAutomationDenied = errors.New("macOS denied access to the dialog; allow Terminal/hobstack in System Settings > Privacy & Security > Automation")

// parseResult turns a dialog command's output into a path or an error.
// Pure (runs nothing), so it can be tested on any OS.
func parseResult(stdout, stderr string, err error) (string, error) {
	if err != nil {
		// osascript reports the cancel as an error with "User canceled" / (-128).
		if strings.Contains(stderr, "User canceled") || strings.Contains(stderr, "(-128)") {
			return "", ErrCanceled
		}
		// -1743: macOS did not allow access to System Events (Automation)
		if strings.Contains(stderr, "-1743") {
			return "", errAutomationDenied
		}
		return "", fmt.Errorf("folder dialog: %w: %s", err, strings.TrimSpace(stderr))
	}
	path := strings.TrimSpace(stdout)
	if path == "" {
		return "", ErrCanceled
	}
	// We cut the trailing slash, but leave a lone "/" (the root).
	if path != "/" {
		path = strings.TrimSuffix(path, "/")
		if path == "" {
			path = "/"
		}
	}
	return path, nil
}

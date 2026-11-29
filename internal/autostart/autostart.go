// Package autostart starts HobStack at the user's login: on Windows a value in
// HKCU\Software\Microsoft\Windows\CurrentVersion\Run, on macOS a LaunchAgent (~/Library/LaunchAgents), on Linux
// a .desktop file in ~/.config/autostart. The command is always `<exe> start --no-open` (no browser at login).
package autostart

import (
	"os"
	"path/filepath"
	"strings"
)

// Args: the arguments HobStack starts with at login.
var Args = []string{"start", "--no-open"}

// Label: the entry's name (the registry value, the LaunchAgent's label).
const Label = "HobStack"

// choiceFile: the marker that the start at login was decided (by default at first start or by the user in Settings).
// Without it, an official version turns it on by itself; after it, the user's choice stays.
const choiceFile = "autostart-chosen"

// Default turns on the start at login only once, if nobody has chosen yet. enabled says whether it turned it on now.
func Default(root, home, exe, logFile string) (enabled bool, err error) {
	if Chosen(root) {
		// the start stays as the user chose it, but it must lead to the current exe (e.g. first started from the
		// Desktop, then installed with the installer: the entry still points to the old exe)
		if Enabled(home, exe) && !strings.Contains(command(home), exe) {
			return false, Enable(home, exe, logFile)
		}
		return false, nil
	}
	if !Enabled(home, exe) {
		if err := Enable(home, exe, logFile); err != nil {
			return false, err
		}
		enabled = true
	}
	return enabled, MarkChosen(root)
}

// Chosen: the start at login was already decided (by default or by the user).
func Chosen(root string) bool {
	_, err := os.Stat(filepath.Join(root, choiceFile))
	return err == nil
}

// MarkChosen records that the start at login is decided; Default no longer changes it.
func MarkChosen(root string) error {
	return os.WriteFile(filepath.Join(root, choiceFile), []byte("1\n"), 0o644)
}

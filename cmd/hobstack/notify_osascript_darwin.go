//go:build darwin

package main

import (
	"log"
	"os/exec"
)

// osascriptNotify: the notification through AppleScript, for the binary started outside HobStack.app (local build,
// tar.gz), where UNUserNotificationCenter does not work. No click (it opens Script Editor). The title and text
// go in as arguments (on run argv), so they need no escaping.
func osascriptNotify(title, body string) {
	script := `on run argv
display notification (item 2 of argv) with title (item 1 of argv)
end run`
	if out, err := exec.Command("osascript", "-e", script, title, body).CombinedOutput(); err != nil {
		log.Printf("notification: %v %s", err, out)
	}
}

//go:build linux

package main

import (
	"context"
	"log"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Notifications on Linux through notify-send (libnotify). With --action and --wait (libnotify 0.7.9+) a click on the
// notification opens the project; old versions do not know the options, then we send without a click. Without notify-send
// or without a desktop nothing happens (a single line in the log).

var notifySend struct {
	sync.Mutex
	path     string
	checked  bool
	noAction bool // old notify-send: without --action
}

func sendNotification(title, body string, onClick func()) {
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return
	}
	notifySend.Lock()
	if !notifySend.checked {
		notifySend.checked = true
		if p, err := exec.LookPath("notify-send"); err == nil {
			notifySend.path = p
		} else {
			log.Printf("notifications: notify-send not found (install libnotify-bin / libnotify)")
		}
	}
	path, noAction := notifySend.path, notifySend.noAction
	notifySend.Unlock()
	if path == "" {
		return
	}
	go func() {
		if !noAction {
			// --wait keeps the process until the notification closes; a limit, so it does not stay hanging
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
			defer cancel()
			out, err := exec.CommandContext(ctx, path, "--app-name=HobStack", "--action=open=Open", "--wait", "--", title, body).CombinedOutput()
			if err == nil {
				if strings.TrimSpace(string(out)) == "open" && onClick != nil {
					onClick()
				}
				return
			}
			if !strings.Contains(strings.ToLower(string(out)), "unknown option") {
				return // closed / expired / cancelled: nothing to do
			}
			notifySend.Lock()
			notifySend.noAction = true
			notifySend.Unlock()
		}
		if out, err := exec.Command(path, "--app-name=HobStack", "--", title, body).CombinedOutput(); err != nil {
			log.Printf("notification: %v %s", err, out)
		}
	}()
}

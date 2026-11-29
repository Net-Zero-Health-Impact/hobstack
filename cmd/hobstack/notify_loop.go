package main

import (
	"context"
	"log"
	"strconv"
	"time"

	"hobstack/internal/notify"
	"hobstack/internal/web"
)

// notifyEvery: how often the loop looks at the projects (quiet 60 s and batching 10 s: 5 s is fine-grained enough).
const notifyEvery = 5 * time.Second

// notifyURL: the project's address in the UI (click on the notification).
func notifyURL(base string, projectID int64) string {
	return base + "#/p/" + strconv.FormatInt(projectID, 10)
}

// notifyLoop watches the projects and sends the system notifications (notify.Watcher decides what and when).
// open opens the UI at the given address (the app window or the browser, per preference).
func notifyLoop(ctx context.Context, src *web.Server, base string, open func(url string)) {
	w := notify.NewWatcher()
	tick := time.NewTicker(notifyEvery)
	defer tick.Stop()
	failed := false
	for {
		snaps, err := src.NotifySnapshots()
		switch {
		case err != nil && !failed:
			log.Printf("notifications: %v", err) // once, until it works again
			failed = true
		case err == nil:
			failed = false
			for _, n := range w.Observe(time.Now(), snaps, src.NotifySettings(), src.Viewing) {
				u := notifyURL(base, n.ProjectID)
				log.Printf("notification: %s · %s", n.Title, n.Body)
				sendNotification(n.Title, n.Body, func() { open(u) })
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

//go:build darwin && cgo

package main

// extern void hsReplyTerminate(void);
import "C"

import (
	"log"
	"sync"
	"time"

	"hobstack/internal/appprefs"
)

// Called from the window (Objective-C, on the main thread); the work goes in a goroutine.

// the window state to write to app.json; a single timer: a mouse move sends many events
var windowSave struct {
	sync.Mutex
	frame appprefs.Frame
	zoom  float64
	timer *time.Timer
}

// goWindowState: the window was moved / resized / hidden or the zoom changed. Writes after 500 ms of quiet.
//
//export goWindowState
func goWindowState(x, y, w, h, zoom C.double) {
	windowHooks.Lock()
	root := windowHooks.root
	windowHooks.Unlock()
	if root == "" {
		return
	}
	windowSave.Lock()
	defer windowSave.Unlock()
	windowSave.frame = appprefs.Frame{X: float64(x), Y: float64(y), W: float64(w), H: float64(h)}
	windowSave.zoom = float64(zoom)
	if windowSave.timer != nil {
		windowSave.timer.Stop()
	}
	windowSave.timer = time.AfterFunc(500*time.Millisecond, func() {
		windowSave.Lock()
		frame, z := windowSave.frame, windowSave.zoom
		windowSave.Unlock()
		err := appprefs.Update(root, func(p *appprefs.Prefs) {
			p.Frame = &frame
			p.Zoom = z
		})
		if err != nil {
			log.Printf("app window: saving size: %v", err)
		}
	})
}

// goWindowReopen: click on the Dock icon / HobStack.app opened again while running.
//
//export goWindowReopen
func goWindowReopen() {
	windowHooks.Lock()
	reopen := windowHooks.reopen
	windowHooks.Unlock()
	if reopen != nil {
		go reopen()
	}
}

// goAppTerminate: Quit from the Dock / logout. Clean stop, without asking (macOS waits for the answer,
// which hsStopApp gives when start has finished).
//
//export goAppTerminate
func goAppTerminate() {
	menuHooks.Lock()
	quit := menuHooks.quit
	menuHooks.Unlock()
	if quit == nil { // HobStack is still starting: nothing to stop cleanly
		C.hsReplyTerminate()
		return
	}
	go quit()
}

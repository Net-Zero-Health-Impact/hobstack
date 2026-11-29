//go:build !(darwin && cgo) && !windows

package main

import "sync"

// No app window (Linux, macOS without cgo): HobStack opens in the browser.

var windowHooks struct {
	sync.Mutex
	root   string
	reopen func()
}

// empty reason: without a window on this platform, Settings shows no choice at all (Reason is for a real error)
func windowAvailable() (bool, string) { return false, "" }

func showWindow(url string) {}

func windowOpen() bool { return false }

func closeWindow() {}

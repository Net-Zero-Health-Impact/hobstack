//go:build !windows && !linux && !(darwin && cgo)

package main

// No icon next to the clock (macOS built without cgo, BSD): HobStack opens from the browser and is
// stopped from Settings.
type tray struct{}

func startTray(open, quit func(), active func() int) *tray { return nil }

func (*tray) Close() {}

func menuBarAvailable() bool { return false }

func runMenuBar() {}

func stopMenuBar() {}

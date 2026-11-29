//go:build darwin && cgo

package main

// #include <stdlib.h>
import "C"

// Called from the menu bar (Objective-C, on the main thread); the heavy work goes in a goroutine.

//export goMenuOpen
func goMenuOpen() {
	menuHooks.Lock()
	open := menuHooks.open
	menuHooks.Unlock()
	if open != nil {
		go open()
	}
}

//export goMenuQuit
func goMenuQuit() {
	menuHooks.Lock()
	quit, active := menuHooks.quit, menuHooks.active
	menuHooks.Unlock()
	if quit == nil {
		return
	}
	if active != nil {
		if n := active(); n > 0 && !confirmQuit(n) {
			return
		}
	}
	go quit()
}

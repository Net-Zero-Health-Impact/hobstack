//go:build darwin && cgo

package main

import "C"

// Called from the floating button (Objective-C, on the main thread); the work goes in a goroutine.

//export goFloatClick
func goFloatClick() {
	floatHooks.Lock()
	open := floatHooks.open
	floatHooks.Unlock()
	if open != nil {
		go open()
	}
}

//export goFloatMoved
func goFloatMoved(x, y C.double) {
	go floatMoved(float64(x), float64(y))
}

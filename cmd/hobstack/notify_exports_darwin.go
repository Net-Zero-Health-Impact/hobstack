//go:build darwin && cgo

package main

import "C"

// goNotifyClick: a click on a HobStack notification (Objective-C, main thread).
//
//export goNotifyClick
func goNotifyClick(id *C.char) {
	notifyClicked(C.GoString(id))
}

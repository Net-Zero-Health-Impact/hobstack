//go:build windows && amd64

package main

import "unsafe"

// The sizes of the Windows SDK structures on x64: if the Go layout deviates, the build fails here
// (the constant index falls outside the array) instead of corrupting memory at runtime.
var (
	_ = [1]struct{}{}[unsafe.Sizeof(notifyIconData{})-976]
	_ = [1]struct{}{}[unsafe.Sizeof(wndClassEx{})-80]
	_ = [1]struct{}{}[unsafe.Sizeof(msg{})-48]
)

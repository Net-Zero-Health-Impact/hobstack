//go:build !(darwin && cgo) && !windows

package main

import "testing"

// without its own window, the "Open HobStack in" setting does not appear: the UI shows it only with a reason or with support
func TestWindowOtherHidesSetting(t *testing.T) {
	ok, reason := windowAvailable()
	if ok || reason != "" {
		t.Fatalf("ok=%v reason=%q", ok, reason)
	}
}

//go:build !windows

package main

// allowForeground: only Windows limits who brings a window to the front.
func allowForeground() {}

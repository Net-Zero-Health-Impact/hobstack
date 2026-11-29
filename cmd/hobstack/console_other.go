//go:build !windows

package main

// setupConsole: only on Windows does HobStack start without a console window (double-click, start at login).
func setupConsole(bool) bool { return false }

func messageBox(string) {}

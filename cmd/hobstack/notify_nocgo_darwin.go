//go:build darwin && !cgo

package main

// Without cgo (cross-compile) there is no UNUserNotificationCenter: only AppleScript, no click.
func sendNotification(title, body string, onClick func()) { osascriptNotify(title, body) }

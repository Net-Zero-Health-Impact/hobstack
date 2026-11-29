//go:build !darwin && !windows && !linux

package main

// On other systems there are no system notifications.
func sendNotification(title, body string, onClick func()) {}

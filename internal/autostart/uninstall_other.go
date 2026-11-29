//go:build !windows

package autostart

// SetInstalledVersion: only the Windows installer has an entry in the programs list.
func SetInstalledVersion(string) {}

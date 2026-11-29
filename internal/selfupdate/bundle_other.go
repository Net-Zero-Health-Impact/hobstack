//go:build !darwin

package selfupdate

// afterSwap: only on macOS can the binary sit in an .app that must be signed again.
func afterSwap(exe, version string) {}

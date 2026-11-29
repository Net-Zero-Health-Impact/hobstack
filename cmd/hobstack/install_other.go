//go:build !linux

package main

import (
	"fmt"
	"os"
)

// install / uninstall: on Windows it is the installer (HobStack-Setup), on macOS HobStack.app from the .dmg.
func install([]string) int {
	fmt.Fprintln(os.Stderr, "On this system use the installer from https://github.com/vladutt/hobstack/releases/latest")
	return 1
}

func uninstall([]string) int { return install(nil) }

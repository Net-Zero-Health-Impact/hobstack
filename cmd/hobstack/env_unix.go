//go:build !windows

package main

import (
	"context"
	"log"
	"os"
	"os/exec"
	"strings"
	"time"
)

const pathMark = "__HOBSTACK_PATH__"

// loginShellPath: started from Finder, from the Dock or at login (launchd / desktop), HobStack gets a minimal PATH
// (/usr/bin:/bin...), and the agents do not find their tools (node, php, composer, go from Homebrew or ~/.local/bin).
// We take the PATH from the user's login shell, like a terminal (as VS Code does). From a terminal (TERM
// set) the PATH is already the right one.
func loginShellPath() {
	if os.Getenv("TERM") != "" {
		return
	}
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/zsh"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, shell, "-ilc", `printf '`+pathMark+`%s`+pathMark+`' "$PATH"`).Output()
	if err != nil {
		log.Printf("PATH from %s: %v", shell, err)
		return
	}
	s := string(out)
	i := strings.Index(s, pathMark)
	j := strings.LastIndex(s, pathMark)
	if i < 0 || j <= i {
		return
	}
	if p := s[i+len(pathMark) : j]; p != "" {
		os.Setenv("PATH", p)
	}
}

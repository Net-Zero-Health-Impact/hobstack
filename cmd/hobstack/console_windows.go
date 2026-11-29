//go:build windows

package main

import (
	"log"
	"os"
	"os/exec"
	"syscall"
	"time"
	"unsafe"
)

var (
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	user32   = syscall.NewLazyDLL("user32.dll")
)

// On Windows the release is built with -H windowsgui: Windows no longer opens any console for it (on Windows 11
// the default console is Windows Terminal, which ShowWindow cannot hide, only minimize; once closed, it stopped HobStack).
// A plain build (go build) stays a console application, as before.

// setupConsole prepares the console at startup; returns true when HobStack runs without a window (log in a file).
func setupConsole(start bool) bool {
	if consoleProcesses() > 0 {
		// console build: from a terminal it stays in the terminal; with only its own console (double-click) we hide it
		if start && consoleProcesses() == 1 {
			hideConsole()
			return true
		}
		return false
	}
	// the GUI exe, without a console
	if !start {
		attachParent() // version / quit / install from cmd or PowerShell: the text appears in the terminal
		return false
	}
	hiddenConsole()
	return true
}

// consoleProcesses: how many processes use our console (0 = we have no console).
func consoleProcesses() int {
	proc := kernel32.NewProc("GetConsoleProcessList")
	if proc.Find() != nil {
		return 0
	}
	ids := make([]uint32, 4)
	n, _, _ := proc.Call(uintptr(unsafe.Pointer(&ids[0])), uintptr(len(ids)))
	return int(n)
}

// hideConsole hides the console window (console build started by double-click).
func hideConsole() {
	get := kernel32.NewProc("GetConsoleWindow")
	show := user32.NewProc("ShowWindow")
	if get.Find() != nil || show.Find() != nil {
		return
	}
	if hwnd, _, _ := get.Call(); hwnd != 0 {
		show.Call(hwnd, 0) // SW_HIDE
	}
}

// hiddenConsole gives the process a console without a window. Without it, every command started by agents (git, claude,
// powershell) would open its own window. We start cmd.exe with CREATE_NO_WINDOW (its console has no window),
// attach to its console and stop it; the console stays as long as we use it, and the children inherit it.
func hiddenConsole() {
	comspec := os.Getenv("ComSpec")
	if comspec == "" {
		comspec = "cmd.exe"
	}
	cmd := exec.Command(comspec, "/q", "/k")
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000} // CREATE_NO_WINDOW
	stdin, err := cmd.StdinPipe()                                     // keeps cmd open until we attach
	if err != nil {
		log.Printf("hidden console: %v", err)
		return
	}
	if err := cmd.Start(); err != nil {
		log.Printf("hidden console: %v", err)
		return
	}
	attach := kernel32.NewProc("AttachConsole")
	ok := false
	for i := 0; i < 100 && !ok; i++ { // cmd's console appears after a few milliseconds
		if r, _, _ := attach.Call(uintptr(cmd.Process.Pid)); r != 0 {
			ok = true
		} else {
			time.Sleep(20 * time.Millisecond)
		}
	}
	stdin.Close()
	cmd.Process.Kill()
	cmd.Wait()
	if !ok {
		log.Printf("hidden console: cannot attach; commands may open their own windows")
	}
}

// attachParent: a GUI exe started from a terminal has no stdout; we attach to the terminal's console. Outputs already
// redirected (pipe, e.g. the update's `version` probe or the installer) stay untouched.
func attachParent() {
	out, _ := syscall.GetStdHandle(syscall.STD_OUTPUT_HANDLE)
	if out != 0 && out != syscall.InvalidHandle {
		return
	}
	attach := kernel32.NewProc("AttachConsole")
	if r, _, _ := attach.Call(uintptr(^uint32(0))); r == 0 { // ATTACH_PARENT_PROCESS
		return
	}
	if f, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0); err == nil {
		os.Stdout, os.Stderr = f, f
		log.SetOutput(f)
	}
}

// messageBox shows an error when HobStack runs without a window.
func messageBox(text string) {
	proc := user32.NewProc("MessageBoxW")
	if proc.Find() != nil {
		return
	}
	t, _ := syscall.UTF16PtrFromString(text)
	c, _ := syscall.UTF16PtrFromString("HobStack")
	proc.Call(0, uintptr(unsafe.Pointer(t)), uintptr(unsafe.Pointer(c)), 0x10) // MB_ICONERROR
}

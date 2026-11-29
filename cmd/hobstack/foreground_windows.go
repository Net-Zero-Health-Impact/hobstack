//go:build windows

package main

// allowForeground: started a second time, the new process (started by the user, so allowed to bring windows to the front) allows
// the running instance to bring its window to the front; otherwise Windows only flashes the taskbar button.
func allowForeground() {
	user32.NewProc("AllowSetForegroundWindow").Call(0xFFFFFFFF) // ASFW_ANY
}

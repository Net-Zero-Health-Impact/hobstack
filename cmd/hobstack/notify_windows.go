//go:build windows

package main

import (
	"log"
	"sync"
	"syscall"
	"unsafe"
)

// Notifications on Windows: the icon balloon next to the clock (Shell_NotifyIconW with NIF_INFO). Windows 10 / 11
// shows it as a notification (toast). Click on it = NIN_BALLOONUSERCLICK on the icon's message (wndProc in tray_windows.go).

const (
	nimModify           = 1
	nifInfo             = 0x10
	niifInfo            = 0x1
	ninBalloonUserClick = 0x0405 // WM_USER + 5
)

// balloonClick: what a click on the last balloon does (Windows shows only one at a time).
var balloonClick struct {
	sync.Mutex
	fn func()
}

func sendNotification(title, body string, onClick func()) {
	t := theTray
	if t == nil || t.hwnd == 0 {
		return // no icon (it did not start): nowhere to put the balloon
	}
	balloonClick.Lock()
	balloonClick.fn = onClick
	balloonClick.Unlock()
	// a copy: t.nid is also read by the icon's thread (add after Explorer restarts)
	nid := notifyIconData{CbSize: t.nid.CbSize, HWnd: t.nid.HWnd, UID: t.nid.UID, UFlags: nifInfo, DwInfoFlags: niifInfo}
	if s, err := syscall.UTF16FromString(title); err == nil {
		copy(nid.SzInfoTitle[:len(nid.SzInfoTitle)-1], s)
	}
	if s, err := syscall.UTF16FromString(body); err == nil {
		copy(nid.SzInfo[:len(nid.SzInfo)-1], s)
	}
	if r, _, err := pShellNotifyIcon.Call(nimModify, uintptr(unsafe.Pointer(&nid))); r == 0 {
		log.Printf("notification: %v", err)
	}
}

// balloonClicked: from wndProc (the icon's thread); the work goes in a goroutine.
func balloonClicked() {
	balloonClick.Lock()
	fn := balloonClick.fn
	balloonClick.fn = nil
	balloonClick.Unlock()
	if fn != nil {
		go fn()
	}
}

//go:build windows

package main

import (
	_ "embed"
	"errors"
	"fmt"
	"log"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/wailsapp/go-webview2/pkg/edge"
	"github.com/wailsapp/go-webview2/webviewloader"

	"hobstack/internal/appprefs"
)

// Own window on Windows: a Win32 window with WebView2 (the Edge engine, installed on Windows 10/11), on its own
// thread (runtime.LockOSThread + COM STA) with its own message loop, separate from the tray icon. Created on the first Open,
// hidden on close (X / Alt+F4 / Ctrl+W), shown again on the next Open, on the same page (as on macOS).
// External links, target=_blank, window.open and the title go through window_shim.js (messages to Go).
//
// If WebView2 does not start (error or nothing within 20 s) it is tried once more after 2 s (after an update, the old
// version's WebView2 processes may still hold the data folder), then HobStack goes to the browser until restart.
// An error must not stop the server: the library calls os.Exit after the error callback, so ours
// never returns (it closes the window and stays in the message loop).

//go:embed window_shim.js
var windowShim string

// windowHooks: set by main before the first showWindow.
var windowHooks struct {
	sync.Mutex
	root   string // data folder (app.json; WebView2 in <data>/webview2)
	reopen func()
}

var (
	ole32 = syscall.NewLazyDLL("ole32.dll")

	pCoInitializeEx           = ole32.NewProc("CoInitializeEx")
	pShowWindow               = user32.NewProc("ShowWindow")
	pIsWindowVisible          = user32.NewProc("IsWindowVisible")
	pIsIconic                 = user32.NewProc("IsIconic")
	pIsZoomed                 = user32.NewProc("IsZoomed")
	pSetWindowPos             = user32.NewProc("SetWindowPos")
	pGetWindowRect            = user32.NewProc("GetWindowRect")
	pSetWindowText            = user32.NewProc("SetWindowTextW")
	pMonitorFromRect          = user32.NewProc("MonitorFromRect")
	pMonitorFromWindow        = user32.NewProc("MonitorFromWindow")
	pGetMonitorInfo           = user32.NewProc("GetMonitorInfoW")
	pGetDpiForWindow          = user32.NewProc("GetDpiForWindow")              // Windows 10 1607+
	pSetThreadDpiAwarenessCtx = user32.NewProc("SetThreadDpiAwarenessContext") // Windows 10 1607+
	pGetKeyState              = user32.NewProc("GetKeyState")
	pLoadCursor               = user32.NewProc("LoadCursorW")
)

const (
	wmMove          = 0x0003
	wmSize          = 0x0005
	wmActivate      = 0x0006
	wmSetFocus      = 0x0007
	wmGetMinMaxInfo = 0x0024
	wmExitSizeMove  = 0x0232
	wmDpiChanged    = 0x02E0
	wmShowApp       = wmApp + 2 // showWindow from another thread: shows the window (wmApp + 1 is the tray icon's)
	wmGiveUp        = wmApp + 3 // WebView2 did not start in time: the window closes
	wmCloseApp      = wmApp + 4 // before restart (update): the window and WebView2 close cleanly

	sizeMinimized = 1

	wsOverlappedWindow = 0x00CF0000
	cwUseDefault       = 0x80000000

	swHide    = 0
	swShow    = 5
	swRestore = 9

	swpNoZOrder   = 0x0004
	swpNoActivate = 0x0010

	monitorDefaultToNull    = 0
	monitorDefaultToPrimary = 1

	vkControl  = 0x11
	vkShift    = 0x10
	vkMenu     = 0x12 // Alt
	vkOemComma = 0xBC

	coinitApartmentThreaded = 0x2
	dpiPerMonitorAwareV2    = ^uintptr(3) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = (HANDLE)-4
	errClassAlreadyExists   = 1410

	startTimeout = 20 * time.Second
	retryDelay   = 2 * time.Second
)

type rect32 struct{ Left, Top, Right, Bottom int32 }

type monitorInfo struct {
	CbSize    uint32
	RcMonitor rect32
	RcWork    rect32
	DwFlags   uint32
}

// appWindow: shared state, under mu (a single window per process).
type appWindow struct {
	mu      sync.Mutex
	started bool       // the first attempt has started
	cur     *winThread // the current attempt
	ready   uintptr    // the HWND, while WebView2 works (0 until then / after an error)
	pending string     // the address requested by showWindow (loaded the first time)
	failed  string     // WebView2 failed for good: until restart the browser is opened
}

var theWindow appWindow

// winThread: one attempt to create the window, with its thread. The top fields are under theWindow.mu; the rest belong to the
// window thread (used only by it and by WndProc, which also runs on it).
type winThread struct {
	attempt int
	h       uintptr // the HWND, for the other goroutines
	ok      bool    // WebView2 started
	dead    bool    // the attempt ended (error, timeout, close)

	hwnd   uintptr
	web    *edge.Chromium
	loaded bool
	origin string
	scale  float64
}

// threads: HWND -> the attempt that created it (for WndProc).
var threads sync.Map

// closeDone: closed by the window after wmCloseApp.
var closeDone chan struct{}

// probe: WebView2 Runtime installed (once per start).
var probe struct {
	once   sync.Once
	ok     bool
	reason string
}

func init() {
	clearWebView2Env() // set by the library at startup; agents have no use for it
}

// clearWebView2Env: the library puts WEBVIEW2_* in the process environment (so as not to read them from the registry); agent commands
// would inherit them, and an agent working on a WebView2 / Tauri / Wails app would get different behavior.
func clearWebView2Env() {
	for _, k := range []string{"WEBVIEW2_PIPE_FOR_SCRIPT_DEBUGGER", "WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS",
		"WEBVIEW2_RELEASE_CHANNEL_PREFERENCE", "WEBVIEW2_BROWSER_EXECUTABLE_FOLDER", "WEBVIEW2_USER_DATA_FOLDER"} {
		os.Unsetenv(k)
	}
}

func windowAvailable() (bool, string) {
	probe.once.Do(func() {
		v, err := webviewloader.GetAvailableCoreWebView2BrowserVersionString("")
		switch {
		case err != nil:
			probe.reason = "WebView2 Runtime check failed: " + err.Error()
		case v == "":
			probe.reason = "WebView2 Runtime is not installed"
		default:
			probe.ok = true
		}
	})
	theWindow.mu.Lock()
	failed := theWindow.failed
	theWindow.mu.Unlock()
	if failed != "" {
		return false, "WebView2 failed: " + failed
	}
	return probe.ok, probe.reason
}

// showWindow creates the window (first time) or brings it to the front; safe from any goroutine.
func showWindow(rawURL string) {
	w := &theWindow
	w.mu.Lock()
	if w.failed != "" {
		w.mu.Unlock()
		openBrowser(rawURL)
		return
	}
	w.pending = rawURL
	start := !w.started
	w.started = true
	hwnd := w.ready
	w.mu.Unlock()
	switch {
	case start:
		startAttempt(0)
	case hwnd != 0:
		pPostMessage.Call(hwnd, wmShowApp, 0, 0)
	}
	// otherwise an attempt is still starting: show the window by itself when WebView2 is ready, with the last requested address
}

// windowOpen: the window is on screen (for the restart after an update: we reopen it).
func windowOpen() bool {
	theWindow.mu.Lock()
	hwnd := theWindow.ready
	theWindow.mu.Unlock()
	if hwnd == 0 {
		return false
	}
	r, _, _ := pIsWindowVisible.Call(hwnd)
	return r != 0
}

// closeWindow: before restart (update) closes the window and WebView2, so the new process finds the data folder
// free, and allows it to bring its window to the front.
func closeWindow() {
	theWindow.mu.Lock()
	hwnd := theWindow.ready
	done := make(chan struct{})
	closeDone = done
	theWindow.mu.Unlock()
	if hwnd == 0 {
		return
	}
	allowForeground()
	pPostMessage.Call(hwnd, wmCloseApp, 0, 0)
	select {
	case <-done:
		time.Sleep(1500 * time.Millisecond) // the WebView2 processes stop after Close, not immediately
	case <-time.After(3 * time.Second):
	}
}

func startAttempt(n int) {
	t := &winThread{attempt: n}
	theWindow.mu.Lock()
	theWindow.cur = t
	theWindow.mu.Unlock()
	go t.run()
	time.AfterFunc(startTimeout, func() { t.giveUp(errors.New("WebView2 did not start in 20 s")) })
}

var registerClass = sync.OnceValue(func() error {
	inst, _, _ := pGetModuleHandle.Call(0)
	big, _, _ := pLoadImage.Call(inst, 1, 1 /* IMAGE_ICON */, 0, 0, 0x40|0x8000 /* LR_DEFAULTSIZE | LR_SHARED */)
	cx, _, _ := pGetSystemMetrics.Call(49) // SM_CXSMICON
	cy, _, _ := pGetSystemMetrics.Call(50)
	small, _, _ := pLoadImage.Call(inst, 1, 1, cx, cy, 0x8000)
	cursor, _, _ := pLoadCursor.Call(0, 32512) // IDC_ARROW
	wc := wndClassEx{LpfnWndProc: syscall.NewCallback(appWndProc), HInstance: inst, HIcon: big, HIconSm: small,
		HCursor: cursor, LpszClassName: utf16("HobStackWindow")}
	wc.CbSize = uint32(unsafe.Sizeof(wc))
	if r, _, err := pRegisterClassEx.Call(uintptr(unsafe.Pointer(&wc))); r == 0 && err != syscall.Errno(errClassAlreadyExists) {
		return fmt.Errorf("RegisterClassEx: %v", err)
	}
	return nil
})

func (t *winThread) run() {
	runtime.LockOSThread() // the window, WebView2 and the message loop stay on this thread
	pCoInitializeEx.Call(0, coinitApartmentThreaded)
	if pSetThreadDpiAwarenessCtx.Find() == nil {
		pSetThreadDpiAwarenessCtx.Call(dpiPerMonitorAwareV2) // otherwise Windows scales it like an image: blurry text
	}

	windowHooks.Lock()
	root := windowHooks.root
	windowHooks.Unlock()
	prefs := appprefs.Prefs{}
	if root != "" {
		prefs = appprefs.Load(root)
	}
	theWindow.mu.Lock()
	if u, err := url.Parse(theWindow.pending); err == nil {
		t.origin = u.Scheme + "://" + u.Host
	}
	theWindow.mu.Unlock()

	if err := registerClass(); err != nil {
		t.abort(err, true)
		return
	}
	inst, _, _ := pGetModuleHandle.Call(0)
	hwnd, _, err := pCreateWindowEx.Call(0, uintptr(unsafe.Pointer(utf16("HobStackWindow"))),
		uintptr(unsafe.Pointer(utf16("HobStack"))), wsOverlappedWindow,
		cwUseDefault, cwUseDefault, cwUseDefault, cwUseDefault, 0, 0, inst, 0)
	if hwnd == 0 {
		t.abort(fmt.Errorf("CreateWindowEx: %v", err), true)
		return
	}
	t.hwnd = hwnd
	threads.Store(hwnd, t)
	theWindow.mu.Lock()
	t.h = hwnd
	theWindow.mu.Unlock()
	t.scale = dpiScale(hwnd)
	r := windowRect(prefs.Frame, workArea(hwnd), t.scale, onScreen)
	pSetWindowPos.Call(hwnd, 0, uintptr(r.X), uintptr(r.Y), uintptr(r.W), uintptr(r.H), swpNoZOrder|swpNoActivate)

	web := edge.NewChromium()
	if root != "" {
		web.DataPath = filepath.Join(root, "webview2")
	}
	web.SetErrorCallback(t.onError)
	web.MessageCallback = func(msg string, _ *edge.ICoreWebView2, _ *edge.ICoreWebView2WebMessageReceivedEventArgs) {
		t.onMessage(msg)
	}
	web.AcceleratorKeyCallback = t.onKey
	web.ProcessFailedCallback = t.onProcessFailed
	t.web = web
	web.Embed(hwnd) // waits for the environment and the controller (pumps messages); errors go to onError
	clearWebView2Env()

	theWindow.mu.Lock()
	dead := t.dead // timed out while waiting: giveUp has already decided what comes next
	theWindow.mu.Unlock()
	if dead {
		if ctl := web.GetController(); ctl != nil {
			closeController(ctl) // it started after all, too late: wmGiveUp has already closed the window
		}
		t.destroy()
		return
	}
	if s, err := web.GetSettings(); err == nil {
		_ = s.PutIsStatusBarEnabled(false) // no link address at the bottom, as in a browser
	}
	web.Init(windowShim)
	if ctl := web.GetController(); ctl != nil {
		_ = ctl.PutZoomFactor(clampZoom(prefs.Zoom))
		if c3 := ctl.GetICoreWebView2Controller3(); c3 != nil {
			// the library turns off scale detection: we provide it (and on WM_DPICHANGED)
			if err := putRasterScale(c3, t.scale); err != nil {
				log.Printf("app window: %v", err)
			}
		}
	}
	web.Resize()

	theWindow.mu.Lock()
	t.ok = true
	theWindow.ready = hwnd
	theWindow.mu.Unlock()
	t.show()
	t.pump()
}

// pump: the window thread's message loop.
func (t *winThread) pump() {
	var m msg
	for {
		r, _, _ := pGetMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			return
		}
		pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		pDispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
	}
}

// show: the first time it loads the page; after that it only brings the window to the front, on the page where it was left.
func (t *winThread) show() {
	theWindow.mu.Lock()
	u := theWindow.pending
	theWindow.mu.Unlock()
	if !t.loaded && u != "" {
		t.web.Navigate(u)
		t.loaded = true
	} else if h := windowHash(u); h != "" {
		t.web.Eval("location.hash='" + h + "'") // click on a notification: the window switches to the project
	}
	if ctl := t.web.GetController(); ctl != nil {
		_ = ctl.PutIsVisible(true)
	}
	if r, _, _ := pIsIconic.Call(t.hwnd); r != 0 {
		pShowWindow.Call(t.hwnd, swRestore)
	} else {
		pShowWindow.Call(t.hwnd, swShow)
	}
	pSetForegroundWindow.Call(t.hwnd)
	t.focus()
}

func (t *winThread) focus() {
	if ctl := t.web.GetController(); ctl != nil {
		_ = ctl.MoveFocus(edge.COREWEBVIEW2_MOVE_FOCUS_REASON_PROGRAMMATIC) // keys go straight to the page
	}
}

// hide: X / Alt+F4 / Ctrl+W. HobStack stays running next to the clock; a hidden page no longer draws.
func (t *winThread) hide() {
	t.saveState()
	if ctl := t.web.GetController(); ctl != nil {
		_ = ctl.PutIsVisible(false)
	}
	pShowWindow.Call(t.hwnd, swHide)
}

// saveState: position, size (not when minimized / maximized) and zoom go into app.json. In place (the file is
// small): two saves in a row cannot be reordered.
func (t *winThread) saveState() {
	windowHooks.Lock()
	root := windowHooks.root
	windowHooks.Unlock()
	if root == "" || t.web == nil {
		return
	}
	var frame *appprefs.Frame
	iconic, _, _ := pIsIconic.Call(t.hwnd)
	zoomed, _, _ := pIsZoomed.Call(t.hwnd)
	var rc rect32
	if iconic == 0 && zoomed == 0 {
		if r, _, _ := pGetWindowRect.Call(t.hwnd, uintptr(unsafe.Pointer(&rc))); r != 0 {
			frame = &appprefs.Frame{X: float64(rc.Left), Y: float64(rc.Top),
				W: float64(rc.Right - rc.Left), H: float64(rc.Bottom - rc.Top)}
		}
	}
	zoom := 0.0
	if ctl := t.web.GetController(); ctl != nil {
		if z, err := ctl.GetZoomFactor(); err == nil {
			zoom = z
		}
	}
	err := appprefs.Update(root, func(p *appprefs.Prefs) {
		if frame != nil {
			p.Frame = frame
		}
		if zoom > 0 {
			p.Zoom = zoom
		}
	})
	if err != nil {
		log.Printf("app window: saving size: %v", err)
	}
}

func (t *winThread) onMessage(raw string) {
	switch action, arg := parseBridge(raw, t.origin); action {
	case "open":
		go openBrowser(arg)
	case "title":
		if arg == "" {
			arg = "HobStack"
		}
		pSetWindowText.Call(t.hwnd, uintptr(unsafe.Pointer(utf16(arg))))
	}
}

// onKey: the window's shortcuts (WebView2 has the rest: Ctrl+C / V, F5, Alt+Left, zoom with Ctrl). The library
// marks the key as unhandled anyway, so it also reaches the page; the page does not use Ctrl+W / Ctrl+,.
func (t *winThread) onKey(vk uint) bool {
	if !keyDown(vkControl) || keyDown(vkMenu) || keyDown(vkShift) {
		return false
	}
	switch vk {
	case 'W':
		t.hide()
		return true
	case vkOemComma:
		t.web.Eval(`location.hash = "#/settings"`)
		return true
	}
	return false
}

func keyDown(vk uintptr) bool {
	r, _, _ := pGetKeyState.Call(vk)
	return r&0x8000 != 0
}

// onProcessFailed: the page process crashed = the page reloads; the WebView2 browser process crashed =
// the window no longer works (the system browser, if it was on screen).
func (t *winThread) onProcessFailed(_ *edge.ICoreWebView2, args *edge.ICoreWebView2ProcessFailedEventArgs) {
	kind, err := args.GetProcessFailedKind()
	if err != nil {
		return
	}
	switch kind {
	case edge.COREWEBVIEW2_PROCESS_FAILED_KIND_BROWSER_PROCESS_EXITED:
		t.abort(errors.New("the WebView2 browser process exited"), false)
	case edge.COREWEBVIEW2_PROCESS_FAILED_KIND_RENDER_PROCESS_EXITED:
		theWindow.mu.Lock()
		u := theWindow.pending
		theWindow.mu.Unlock()
		if u != "" {
			t.web.Navigate(u)
		}
	}
}

// onError: the library would stop the whole process after the callback (os.Exit), so we do not return: we close the window and
// stay in the thread's message loop (without it, messages sent to the thread's windows would wait forever).
func (t *winThread) onError(err error) {
	if err == nil {
		return
	}
	t.abort(err, false)
	t.pump()
	select {}
}

// abort: on the window thread. Closes the window and decides what comes next (a new attempt or the browser).
func (t *winThread) abort(err error, startup bool) {
	theWindow.mu.Lock()
	if t.dead {
		theWindow.mu.Unlock()
		return
	}
	t.dead = true
	ok := t.ok
	theWindow.mu.Unlock()
	visible := false
	if t.hwnd != 0 {
		r, _, _ := pIsWindowVisible.Call(t.hwnd)
		visible = r != 0
	}
	t.destroy()
	t.after(err, !ok || startup || visible)
}

// giveUp: from the timer, if WebView2 did not start within startTimeout.
func (t *winThread) giveUp(err error) {
	theWindow.mu.Lock()
	if t.ok || t.dead {
		theWindow.mu.Unlock()
		return
	}
	t.dead = true
	hwnd := t.h
	theWindow.mu.Unlock()
	if hwnd != 0 {
		pPostMessage.Call(hwnd, wmGiveUp, 0, 0) // the thread is still in Embed, which pumps messages
	}
	t.after(err, true)
}

// after: attempt t ended with err. First attempt, before it started: one more after 2 s. Otherwise the browser
// until restart (and the page in the browser now, if the user was waiting for it).
func (t *winThread) after(err error, openNow bool) {
	theWindow.mu.Lock()
	if theWindow.cur != t {
		theWindow.mu.Unlock()
		return
	}
	theWindow.ready = 0
	retry := !t.ok && t.attempt == 0
	if !retry {
		theWindow.failed = err.Error()
	}
	u := theWindow.pending
	theWindow.mu.Unlock()
	if retry {
		log.Printf("app window: %v; trying again", err)
		time.AfterFunc(retryDelay, func() { startAttempt(1) })
		return
	}
	log.Printf("app window: %v (opening the browser instead)", err)
	if openNow && u != "" {
		go openBrowser(u)
	}
}

// destroy: on the window thread. Closes WebView2 (its processes stop) and the window.
func (t *winThread) destroy() {
	if t.web != nil {
		if ctl := t.web.GetController(); ctl != nil {
			closeController(ctl)
		}
		t.web = nil
	}
	if t.hwnd != 0 {
		threads.Delete(t.hwnd)
		pDestroyWindow.Call(t.hwnd)
		t.hwnd = 0
	}
}

// closeController: ICoreWebView2Controller::Close (the library does not expose it). Slot 24 in the vtable: 3 from IUnknown,
// then the controller's methods in the order of WebView2.h (the last one before get_CoreWebView2).
func closeController(ctl *edge.ICoreWebView2Controller) {
	vtbl := *(**[25]uintptr)(unsafe.Pointer(ctl))
	syscall.SyscallN(vtbl[24], uintptr(unsafe.Pointer(ctl)))
}

func appWndProc(hwnd, message, wparam, lparam uintptr) uintptr {
	v, _ := threads.Load(hwnd)
	t, _ := v.(*winThread)
	if t != nil && t.web != nil {
		switch message {
		case wmSize:
			if ctl := t.web.GetController(); ctl != nil {
				vis, _, _ := pIsWindowVisible.Call(hwnd)
				_ = ctl.PutIsVisible(wparam != sizeMinimized && vis != 0)
			}
			t.web.Resize()
		case wmMove:
			if ctl := t.web.GetController(); ctl != nil {
				_ = ctl.NotifyParentWindowPositionChanged()
			}
		case wmSetFocus:
			t.focus()
		case wmActivate:
			if wparam&0xffff == 0 { // WA_INACTIVE: the user switched elsewhere (e.g. Quit from the tray icon)
				t.saveState()
			}
		case wmExitSizeMove:
			t.saveState()
		case wmClose:
			t.hide()
			return 0
		case wmShowApp:
			theWindow.mu.Lock()
			ok := t.ok && !t.dead
			theWindow.mu.Unlock()
			if ok {
				t.show()
			}
			return 0
		case wmCloseApp:
			t.saveState()
			theWindow.mu.Lock()
			t.dead = true
			theWindow.ready = 0
			done := closeDone
			theWindow.mu.Unlock()
			t.destroy()
			if done != nil {
				close(done)
			}
			return 0
		case wmDpiChanged:
			// the window moved to a monitor with a different scale: the size suggested by Windows and the page scale
			t.scale = scaleFromDPI(uint32(wparam >> 16 & 0xffff)) // HIWORD = the DPI on Y (equal to X)
			rc := *(**rect32)(unsafe.Pointer(&lparam))
			pSetWindowPos.Call(hwnd, 0, uintptr(rc.Left), uintptr(rc.Top), uintptr(rc.Right-rc.Left),
				uintptr(rc.Bottom-rc.Top), swpNoZOrder|swpNoActivate)
			if ctl := t.web.GetController(); ctl != nil {
				if c3 := ctl.GetICoreWebView2Controller3(); c3 != nil {
					if err := putRasterScale(c3, t.scale); err != nil {
						log.Printf("app window: %v", err)
					}
				}
			}
			return 0
		case wmGetMinMaxInfo:
			// MINMAXINFO: ptReserved, ptMaxSize, ptMaxPosition, ptMinTrackSize, ptMaxTrackSize
			pts := *(**[5]point)(unsafe.Pointer(&lparam)) // lparam is the address of the structure (the form go vet accepts)
			pts[3] = point{int32(float64(minWinW) * t.scale), int32(float64(minWinH) * t.scale)}
			return 0
		}
	}
	if t != nil && message == wmGiveUp {
		t.destroy()
		return 0
	}
	r, _, _ := pDefWindowProc.Call(hwnd, message, wparam, lparam)
	return r
}

// workArea: the work area (without the taskbar) of the window's monitor.
func workArea(hwnd uintptr) winRect {
	mon, _, _ := pMonitorFromWindow.Call(hwnd, monitorDefaultToPrimary)
	mi := monitorInfo{}
	mi.CbSize = uint32(unsafe.Sizeof(mi))
	if r, _, _ := pGetMonitorInfo.Call(mon, uintptr(unsafe.Pointer(&mi))); r == 0 {
		return winRect{0, 0, defaultWinW, defaultWinH}
	}
	rc := mi.RcWork
	return winRect{int(rc.Left), int(rc.Top), int(rc.Right - rc.Left), int(rc.Bottom - rc.Top)}
}

// onScreen: the title bar of the saved size is on a monitor (otherwise the window could no longer be grabbed with the mouse).
func onScreen(r winRect) bool {
	strip := rect32{int32(r.X), int32(r.Y), int32(r.X + r.W), int32(r.Y + 30)}
	mon, _, _ := pMonitorFromRect.Call(uintptr(unsafe.Pointer(&strip)), monitorDefaultToNull)
	return mon != 0
}

func dpiScale(hwnd uintptr) float64 {
	if pGetDpiForWindow.Find() != nil {
		return 1
	}
	dpi, _, _ := pGetDpiForWindow.Call(hwnd)
	return scaleFromDPI(uint32(dpi))
}

// putRasterScale gives the DPI scale to the WebView2 page. We do not use c3.PutRasterizationScale from go-webview2 v1.0.23:
// it sends a pointer to a double (&scale), but the COM method put_RasterizationScale takes the double by value, so
// the call failed or set a wrong value and the page stayed at scale 1 (everything small at 125% / 150%). As for
// PutZoomFactor in the same library, we send the double's bits: on windows/amd64 Go's stdcall call copies the
// first 4 arguments into XMM0-3 as well, so the method receives it correctly. Only for amd64 (the only Windows build in the
// release): on arm64 a double goes in floating-point registers, and on 386 it takes two stack slots.
// The library (Chromium.Embed) sets BoundsMode = raw pixels and turns off ShouldDetectMonitorScaleChanges, so the page
// scale comes only from here (at startup and on WM_DPICHANGED).
func putRasterScale(c3 *edge.ICoreWebView2Controller3, s float64) error {
	hr, _, _ := c3.Vtbl.PutRasterizationScale.Call(uintptr(unsafe.Pointer(c3)), uintptr(math.Float64bits(s)))
	if hr != 0 { // S_OK
		return fmt.Errorf("put_RasterizationScale(%v): HRESULT 0x%08x", s, uint32(hr))
	}
	return nil
}

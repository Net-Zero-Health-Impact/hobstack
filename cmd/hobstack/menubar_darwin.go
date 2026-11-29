//go:build darwin && cgo

package main

// The menu bar on macOS (the H next to the clock): NSStatusItem with the Open HobStack / Quit HobStack menu.
// Cocoa needs the main thread: init blocks the main goroutine on it, main runs the application (start) in a
// goroutine and the Cocoa loop ([NSApp run]) on the main thread until stopMenuBar. No icon in the Dock
// (NSApplicationActivationPolicyAccessory). The Objective-C code lives here, in the preamble (no //export in this
// file); the functions called from the menu are in menubar_exports_darwin.go.

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Cocoa
#import <Cocoa/Cocoa.h>
#include <stdlib.h>

extern void goMenuOpen(void);
extern int hsTerminatePending(void); // window_darwin.go
extern void hsReplyTerminate(void);
extern void goMenuQuit(void);

@interface HSMenuTarget : NSObject
@end
@implementation HSMenuTarget
- (void)open:(id)sender { goMenuOpen(); }
- (void)quit:(id)sender { goMenuQuit(); }
@end

static NSStatusItem *hsItem;
static HSMenuTarget *hsTarget;

static void hsRunApp(void) {
	@autoreleasepool {
		[NSApplication sharedApplication];
		[NSApp setActivationPolicy:NSApplicationActivationPolicyAccessory];
		[NSApp run];
	}
}

static void hsShowStatusItem(const void *png, int len) {
	NSData *data = [NSData dataWithBytes:png length:len]; // the copy, before dispatch
	dispatch_async(dispatch_get_main_queue(), ^{
		if (hsItem != nil) return;
		hsTarget = [HSMenuTarget new];
		hsItem = [[NSStatusBar systemStatusBar] statusItemWithLength:NSSquareStatusItemLength];
		NSImage *img = [[NSImage alloc] initWithData:data];
		[img setSize:NSMakeSize(18, 18)];
		[img setTemplate:YES]; // white / black depending on the bar's theme
		hsItem.button.image = img;
		hsItem.button.toolTip = @"HobStack";
		NSMenu *menu = [NSMenu new];
		NSMenuItem *open = [[NSMenuItem alloc] initWithTitle:@"Open HobStack" action:@selector(open:) keyEquivalent:@""];
		open.target = hsTarget;
		[menu addItem:open];
		[menu addItem:[NSMenuItem separatorItem]];
		NSMenuItem *quit = [[NSMenuItem alloc] initWithTitle:@"Quit HobStack" action:@selector(quit:) keyEquivalent:@"q"];
		quit.target = hsTarget;
		[menu addItem:quit];
		hsItem.menu = menu;
	});
}

// hsConfirm: called from the menu, so on the main thread. 1 = Quit.
static int hsConfirm(const char *text) {
	NSAlert *a = [NSAlert new];
	a.messageText = @"Quit HobStack?";
	a.informativeText = [NSString stringWithUTF8String:text];
	[a addButtonWithTitle:@"Quit"];
	[a addButtonWithTitle:@"Cancel"];
	[NSApp activateIgnoringOtherApps:YES];
	return [a runModal] == NSAlertFirstButtonReturn ? 1 : 0;
}

// hsStopApp removes the icon and stops the loop; [NSApp stop:] only takes effect after an event, so we send one.
static void hsStopApp(void) {
	if (hsTerminatePending()) { // Quit from Dock / logout: macOS waits for the answer, then exits on its own
		hsReplyTerminate();
		return;
	}
	dispatch_async(dispatch_get_main_queue(), ^{
		if (hsItem != nil) {
			[[NSStatusBar systemStatusBar] removeStatusItem:hsItem];
			hsItem = nil;
		}
		[NSApp stop:nil];
		NSEvent *e = [NSEvent otherEventWithType:NSEventTypeApplicationDefined location:NSZeroPoint modifierFlags:0
			timestamp:0 windowNumber:0 context:nil subtype:0 data1:0 data2:0];
		[NSApp postEvent:e atStart:YES];
	});
}
*/
import "C"

import (
	_ "embed"
	"fmt"
	"runtime"
	"sync"
	"unsafe"
)

func init() { runtime.LockOSThread() } // the main goroutine stays on the main thread (required by Cocoa)

//go:embed menubar.png
var menubarPNG []byte

// menuHooks: what Open / Quit do; startTray sets them once HobStack listens on the port.
var menuHooks struct {
	sync.Mutex
	open, quit func()
	active     func() int
}

// menuBarAvailable: on macOS (cgo build) start runs with the menu bar.
func menuBarAvailable() bool { return true }

// runMenuBar runs the Cocoa loop on the main thread until stopMenuBar.
func runMenuBar() {
	installAppDelegate() // Dock / reopen / Quit from Dock (window_darwin.go)
	C.hsRunApp()
}

func stopMenuBar() { C.hsStopApp() }

type tray struct{}

// startTray puts the H in the menu bar (when HobStack is ready); the icon disappears at stopMenuBar.
func startTray(open, quit func(), active func() int) *tray {
	menuHooks.Lock()
	menuHooks.open, menuHooks.quit, menuHooks.active = open, quit, active
	menuHooks.Unlock()
	C.hsShowStatusItem(unsafe.Pointer(&menubarPNG[0]), C.int(len(menubarPNG)))
	return &tray{}
}

func (*tray) Close() {}

// confirmQuit: with agents working, it asks (on the main thread, called from the menu).
func confirmQuit(n int) bool {
	text := C.CString(fmt.Sprintf("%d agent(s) are working right now. Their tasks go back to Queued and continue the next time HobStack starts.", n))
	defer C.free(unsafe.Pointer(text))
	return C.hsConfirm(text) == 1
}

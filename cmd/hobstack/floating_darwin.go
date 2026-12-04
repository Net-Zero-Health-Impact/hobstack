//go:build darwin && cgo

package main

// The floating button on the desktop (Settings > App): a round HobStack button above all windows, on every Space
// and over full-screen apps. A borderless, non-activating NSPanel: clicking it does not take the focus from the
// app the user is in (openUI brings HobStack forward afterwards). A press that moves less than 4 pt is a click
// (goFloatClick); a longer one drags the panel and saves its origin when released (goFloatMoved). The exported
// functions are in floating_exports_darwin.go; where the button goes is decided by floatOrigin (floating_logic.go).

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Cocoa
#import <Cocoa/Cocoa.h>

extern void goFloatClick(void);
extern void goFloatMoved(double x, double y);

#define HS_FLOAT_SIZE 48.0
#define HS_FLOAT_CLICK 4.0 // a press that moves less than this is a click, not a drag

@interface HSFloatPanel : NSPanel
@end
@implementation HSFloatPanel
- (BOOL)canBecomeKeyWindow { return NO; }
- (BOOL)canBecomeMainWindow { return NO; }
@end

@interface HSFloatView : NSView
@property (strong) NSImage *image;
@end
@implementation HSFloatView {
	NSPoint startMouse;  // screen coordinates of the press
	NSPoint startOrigin; // the panel's origin at the press
	BOOL dragging;
}
- (BOOL)acceptsFirstMouse:(NSEvent *)e { return YES; } // the first click works without activating HobStack
- (void)resetCursorRects { [self addCursorRect:self.bounds cursor:[NSCursor pointingHandCursor]]; }
- (void)drawRect:(NSRect)r {
	NSRect b = NSInsetRect(self.bounds, 1, 1);
	NSBezierPath *circle = [NSBezierPath bezierPathWithOvalInRect:b];
	[NSGraphicsContext saveGraphicsState];
	[circle addClip];
	// the icon is a rounded square: scaled a little so its corners fall outside the circle
	NSRect img = NSInsetRect(b, -b.size.width * 0.06, -b.size.height * 0.06);
	[self.image drawInRect:img fromRect:NSZeroRect operation:NSCompositingOperationSourceOver fraction:1.0];
	[NSGraphicsContext restoreGraphicsState];
	[[NSColor colorWithWhite:0 alpha:0.18] setStroke];
	circle.lineWidth = 1;
	[circle stroke];
}
- (void)mouseDown:(NSEvent *)e {
	startMouse = [NSEvent mouseLocation];
	startOrigin = self.window.frame.origin;
	dragging = NO;
}
- (void)mouseDragged:(NSEvent *)e {
	NSPoint p = [NSEvent mouseLocation];
	CGFloat dx = p.x - startMouse.x, dy = p.y - startMouse.y;
	if (!dragging && hypot(dx, dy) < HS_FLOAT_CLICK) return;
	dragging = YES;
	[self.window setFrameOrigin:NSMakePoint(startOrigin.x + dx, startOrigin.y + dy)];
}
- (void)mouseUp:(NSEvent *)e {
	if (!dragging) {
		goFloatClick();
		return;
	}
	dragging = NO;
	NSPoint o = self.window.frame.origin;
	goFloatMoved(o.x, o.y);
}
@end

static HSFloatPanel *hsFloat;

// hsFloatScreens writes the visible frames of the screens (x, y, w, h; the main screen first) into out and returns
// how many; NSScreen is read on the main thread.
static int hsFloatScreens(double *out, int max) {
	__block int n = 0;
	void (^read)(void) = ^{
		for (NSScreen *s in [NSScreen screens]) {
			if (n >= max) break;
			NSRect f = s.visibleFrame;
			out[n*4] = f.origin.x;
			out[n*4+1] = f.origin.y;
			out[n*4+2] = f.size.width;
			out[n*4+3] = f.size.height;
			n++;
		}
	};
	if ([NSThread isMainThread]) read();
	else dispatch_sync(dispatch_get_main_queue(), read);
	return n;
}

// hsFloatShow creates the panel the first time, then moves it to (x, y) and shows it.
static void hsFloatShow(double x, double y, const void *png, int len) {
	NSData *data = [NSData dataWithBytes:png length:len]; // the copy, before dispatch
	dispatch_async(dispatch_get_main_queue(), ^{
		if (hsFloat == nil) {
			NSRect r = NSMakeRect(x, y, HS_FLOAT_SIZE, HS_FLOAT_SIZE);
			hsFloat = [[HSFloatPanel alloc] initWithContentRect:r
				styleMask:NSWindowStyleMaskBorderless | NSWindowStyleMaskNonactivatingPanel
				backing:NSBackingStoreBuffered defer:NO];
			hsFloat.level = NSStatusWindowLevel;
			hsFloat.collectionBehavior = NSWindowCollectionBehaviorCanJoinAllSpaces |
				NSWindowCollectionBehaviorFullScreenAuxiliary | NSWindowCollectionBehaviorStationary;
			hsFloat.opaque = NO;
			hsFloat.backgroundColor = [NSColor clearColor];
			hsFloat.hasShadow = YES;
			hsFloat.hidesOnDeactivate = NO; // HobStack is usually not the active app
			hsFloat.releasedWhenClosed = NO;
			hsFloat.floatingPanel = YES;
			hsFloat.becomesKeyOnlyIfNeeded = YES;
			HSFloatView *v = [[HSFloatView alloc] initWithFrame:NSMakeRect(0, 0, HS_FLOAT_SIZE, HS_FLOAT_SIZE)];
			v.image = [[NSImage alloc] initWithData:data];
			v.toolTip = @"Open HobStack";
			hsFloat.contentView = v;
		}
		[hsFloat setFrameOrigin:NSMakePoint(x, y)];
		[hsFloat orderFrontRegardless];
	});
}

// hsFloatMove: after a drag, the button settles inside the screen's visible frame (floatClamp).
static void hsFloatMove(double x, double y) {
	dispatch_async(dispatch_get_main_queue(), ^{
		if (hsFloat == nil) return;
		NSRect f = hsFloat.frame;
		if (f.origin.x == x && f.origin.y == y) return;
		f.origin = NSMakePoint(x, y);
		[hsFloat setFrame:f display:YES animate:YES];
	});
}

static void hsFloatHide(void) {
	dispatch_async(dispatch_get_main_queue(), ^{
		[hsFloat orderOut:nil];
	});
}
*/
import "C"

import (
	_ "embed"
	"log"
	"sync"
	"unsafe"

	"hobstack/internal/appprefs"
)

//go:embed appicon.png
var floatIconPNG []byte

// floatHooks: the data folder (for floatPos) and what a click does; set by main before the button is shown.
var floatHooks struct {
	sync.Mutex
	root string
	open func()
}

func floatingSupported() bool { return true }

func setFloatingHooks(root string, open func()) {
	floatHooks.Lock()
	floatHooks.root, floatHooks.open = root, open
	floatHooks.Unlock()
}

// showFloating shows the button at its saved position (or the default corner) or hides it.
func showFloating(on bool) {
	if !on {
		C.hsFloatHide()
		return
	}
	floatHooks.Lock()
	root := floatHooks.root
	floatHooks.Unlock()
	o := floatOrigin(appprefs.Load(root).FloatPos, floatScreens())
	C.hsFloatShow(C.double(o.X), C.double(o.Y), unsafe.Pointer(&floatIconPNG[0]), C.int(len(floatIconPNG)))
}

// floatScreens: the visible frames of the screens, the main screen first.
func floatScreens() []rect {
	const maxScreens = 8
	var buf [maxScreens * 4]C.double
	n := int(C.hsFloatScreens(&buf[0], maxScreens))
	screens := make([]rect, n)
	for i := range screens {
		screens[i] = rect{float64(buf[i*4]), float64(buf[i*4+1]), float64(buf[i*4+2]), float64(buf[i*4+3])}
	}
	return screens
}

// floatMoved: the user dropped the button at (x, y); it settles fully inside a screen (over the Dock or the menu
// bar it would not be restored at the next start) and that position is saved.
func floatMoved(x, y float64) {
	floatHooks.Lock()
	root := floatHooks.root
	floatHooks.Unlock()
	p := floatClamp(appprefs.Point{X: x, Y: y}, floatScreens())
	C.hsFloatMove(C.double(p.X), C.double(p.Y))
	if root == "" {
		return
	}
	if err := appprefs.Update(root, func(pr *appprefs.Prefs) { pr.FloatPos = &p }); err != nil {
		log.Printf("floating button: save position: %v", err)
	}
}

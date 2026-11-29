//go:build darwin && cgo

package main

// The app's own window on macOS: an NSWindow with a WKWebView that shows the UI from 127.0.0.1 (the same one as in the browser).
// Everything runs on the main thread (dispatch_async on the main queue), in the [NSApp run] loop from menubar_darwin.go.
// What the browser gives for free and we do here: the confirm / alert / prompt dialogs, file picking, the Edit menu
// (without it Cmd+C / Cmd+V do not work), Back / Forward / zoom, external links in the system browser.
// When closed, the window is only hidden (the page and the streams stay), and the app leaves the Dock.
// The Objective-C code lives in the preamble (no //export here); the functions called from Objective-C are in
// window_exports_darwin.go.

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Cocoa -framework WebKit
#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#include <stdlib.h>

extern void goWindowState(double x, double y, double w, double h, double zoom);
extern void goWindowReopen(void);
extern void goAppTerminate(void);
extern void goMenuQuit(void);

static int hsVisible;          // the window is on screen (written only on the main thread)
static int hsTerminating;      // applicationShouldTerminate returned NSTerminateLater

@interface HSWindowCtl : NSObject <NSWindowDelegate, WKNavigationDelegate, WKUIDelegate>
@property (strong) NSWindow *window;
@property (strong) WKWebView *web;
@property (copy) NSString *origin;
@end

static NSString *hsOriginOf(NSURL *u) {
	if (u.scheme == nil || u.host == nil) return @"";
	NSNumber *port = u.port;
	if (port == nil) return [NSString stringWithFormat:@"%@://%@", u.scheme.lowercaseString, u.host.lowercaseString];
	return [NSString stringWithFormat:@"%@://%@:%@", u.scheme.lowercaseString, u.host.lowercaseString, port];
}

static NSMenuItem *hsItem(NSString *title, SEL action, NSString *key, id target) {
	NSMenuItem *it = [[NSMenuItem alloc] initWithTitle:title action:action keyEquivalent:key];
	it.target = target;
	return it;
}

@implementation HSWindowCtl

// // frame: saved x,y,w,h (w <= 0 = nothing saved); used only if it stays visible on a screen
- (NSRect)initialFrameX:(double)x y:(double)y w:(double)w h:(double)h {
	NSRect saved = NSMakeRect(x, y, w, h);
	if (w >= 400 && h >= 300) {
		for (NSScreen *s in [NSScreen screens]) {
			NSRect in = NSIntersectionRect(saved, s.visibleFrame);
			if (in.size.width >= 100 && in.size.height >= 100) return saved;
		}
	}
	NSRect vis = [NSScreen mainScreen].visibleFrame;
	CGFloat fw = MIN(1400, vis.size.width), fh = MIN(900, vis.size.height);
	return NSMakeRect(vis.origin.x + (vis.size.width - fw) / 2, vis.origin.y + (vis.size.height - fh) / 2, fw, fh);
}

- (void)buildMenu {
	NSMenu *main = [NSMenu new];

	NSMenuItem *appItem = [NSMenuItem new];
	NSMenu *app = [[NSMenu alloc] initWithTitle:@"HobStack"];
	[app addItem:hsItem(@"About HobStack", @selector(orderFrontStandardAboutPanel:), @"", NSApp)];
	[app addItem:[NSMenuItem separatorItem]];
	[app addItem:hsItem(@"Settings…", @selector(openSettings:), @",", self)];
	[app addItem:[NSMenuItem separatorItem]];
	[app addItem:hsItem(@"Quit HobStack", @selector(quitApp:), @"q", self)];
	appItem.submenu = app;
	[main addItem:appItem];

	NSMenuItem *editItem = [NSMenuItem new];
	NSMenu *edit = [[NSMenu alloc] initWithTitle:@"Edit"];
	[edit addItem:hsItem(@"Undo", NSSelectorFromString(@"undo:"), @"z", nil)];
	NSMenuItem *redo = hsItem(@"Redo", NSSelectorFromString(@"redo:"), @"z", nil);
	redo.keyEquivalentModifierMask = NSEventModifierFlagCommand | NSEventModifierFlagShift;
	[edit addItem:redo];
	[edit addItem:[NSMenuItem separatorItem]];
	[edit addItem:hsItem(@"Cut", @selector(cut:), @"x", nil)];
	[edit addItem:hsItem(@"Copy", @selector(copy:), @"c", nil)];
	[edit addItem:hsItem(@"Paste", @selector(paste:), @"v", nil)];
	[edit addItem:hsItem(@"Select All", @selector(selectAll:), @"a", nil)];
	editItem.submenu = edit;
	[main addItem:editItem];

	NSMenuItem *viewItem = [NSMenuItem new];
	NSMenu *view = [[NSMenu alloc] initWithTitle:@"View"];
	[view addItem:hsItem(@"Reload", @selector(reloadPage:), @"r", self)];
	[view addItem:[NSMenuItem separatorItem]];
	[view addItem:hsItem(@"Back", @selector(goBackPage:), @"[", self)];
	[view addItem:hsItem(@"Forward", @selector(goForwardPage:), @"]", self)];
	[view addItem:[NSMenuItem separatorItem]];
	[view addItem:hsItem(@"Zoom In", @selector(zoomIn:), @"=", self)];
	[view addItem:hsItem(@"Zoom Out", @selector(zoomOut:), @"-", self)];
	[view addItem:hsItem(@"Actual Size", @selector(zoomReset:), @"0", self)];
	viewItem.submenu = view;
	[main addItem:viewItem];

	NSMenuItem *winItem = [NSMenuItem new];
	NSMenu *win = [[NSMenu alloc] initWithTitle:@"Window"];
	[win addItem:hsItem(@"Minimize", @selector(performMiniaturize:), @"m", nil)];
	[win addItem:hsItem(@"Close", @selector(performClose:), @"w", nil)];
	winItem.submenu = win;
	[main addItem:winItem];
	NSApp.windowsMenu = win;

	NSApp.mainMenu = main;
}

- (void)createWithFrame:(NSRect)frame zoom:(double)zoom {
	self.window = [[NSWindow alloc] initWithContentRect:NSMakeRect(0, 0, 800, 600)
		styleMask:NSWindowStyleMaskTitled | NSWindowStyleMaskClosable | NSWindowStyleMaskMiniaturizable | NSWindowStyleMaskResizable
		backing:NSBackingStoreBuffered defer:NO];
	self.window.releasedWhenClosed = NO;
	self.window.title = @"HobStack";
	self.window.minSize = NSMakeSize(480, 360);
	self.window.delegate = self;
	[self.window setFrame:frame display:NO];

	WKWebViewConfiguration *cfg = [WKWebViewConfiguration new];
	WKUserScript *mark = [[WKUserScript alloc] initWithSource:@"window.hobstackApp={platform:\"darwin\"};"
		injectionTime:WKUserScriptInjectionTimeAtDocumentStart forMainFrameOnly:YES];
	[cfg.userContentController addUserScript:mark];
	self.web = [[WKWebView alloc] initWithFrame:self.window.contentView.bounds configuration:cfg];
	self.web.autoresizingMask = NSViewWidthSizable | NSViewHeightSizable;
	self.web.navigationDelegate = self;
	self.web.UIDelegate = self;
	self.web.allowsBackForwardNavigationGestures = YES;
	if (zoom > 0) self.web.pageZoom = zoom;
	if (@available(macOS 13.3, *)) self.web.inspectable = YES; // Safari > Develop, for debugging
	[self.web addObserver:self forKeyPath:@"title" options:NSKeyValueObservingOptionNew context:nil];
	[self.window.contentView addSubview:self.web];
	[self buildMenu];
}

- (void)showURL:(NSString *)url frame:(NSRect)frame zoom:(double)zoom {
	if (self.window == nil) {
		[self createWithFrame:frame zoom:zoom];
		[self.web loadRequest:[NSURLRequest requestWithURL:[NSURL URLWithString:url]]];
	}
	// the Accessory -> Regular switch only applies on the next cycle: we do the activation and "key" (keyboard in the window)
	// afterwards; otherwise the window appears in front, but Cmd+W / Cmd+C / Cmd+K do not reach it until a click
	[NSApp setActivationPolicy:NSApplicationActivationPolicyRegular];
	[self.window orderFrontRegardless];
	hsVisible = 1;
	dispatch_async(dispatch_get_main_queue(), ^{
		[NSApp activateIgnoringOtherApps:YES];
		[self.window makeKeyAndOrderFront:nil];
	});
}

// // makeKey: called when the app becomes active (Dock, Cmd+Tab, open): the visible window gets the keyboard
- (void)makeKey {
	if (self.window != nil && self.window.isVisible && !self.window.isKeyWindow) [self.window makeKeyAndOrderFront:nil];
}

- (void)observeValueForKeyPath:(NSString *)keyPath ofObject:(id)object change:(NSDictionary *)change context:(void *)context {
	NSString *t = self.web.title;
	self.window.title = t.length ? t : @"HobStack";
}

// // closing only hides the window: the page, the streams and the position in the UI stay for the next Open
// // saveState: size, position and zoom go to app.json (Go writes them with a delay, after the last change),
// // so they stay even when the app stops with the window open (Cmd+Q, update, logout)
- (void)saveState {
	NSRect f = self.window.frame;
	goWindowState(f.origin.x, f.origin.y, f.size.width, f.size.height, self.web.pageZoom);
}
- (void)windowDidEndLiveResize:(NSNotification *)n { [self saveState]; }
- (void)windowDidMove:(NSNotification *)n { [self saveState]; }

- (BOOL)windowShouldClose:(NSWindow *)sender {
	[self saveState];
	[self.window orderOut:nil];
	hsVisible = 0;
	[NSApp setActivationPolicy:NSApplicationActivationPolicyAccessory];
	return NO;
}

- (void)openSettings:(id)sender {
	[self.web evaluateJavaScript:@"location.hash='#/settings'" completionHandler:nil];
}
- (void)quitApp:(id)sender { goMenuQuit(); }
- (void)reloadPage:(id)sender { [self.web reload]; }
- (void)goBackPage:(id)sender { [self.web goBack]; }
- (void)goForwardPage:(id)sender { [self.web goForward]; }
- (void)zoomIn:(id)sender { self.web.pageZoom = MIN(3.0, self.web.pageZoom + 0.1); [self saveState]; }
- (void)zoomOut:(id)sender { self.web.pageZoom = MAX(0.5, self.web.pageZoom - 0.1); [self saveState]; }
- (void)zoomReset:(id)sender { self.web.pageZoom = 1.0; [self saveState]; }

// // navigations of the main frame to another origin (GitHub, skills.sh, mailto...) go to the system browser
- (void)webView:(WKWebView *)webView decidePolicyForNavigationAction:(WKNavigationAction *)action
	decisionHandler:(void (^)(WKNavigationActionPolicy))decisionHandler {
	NSURL *u = action.request.URL;
	BOOL mainFrame = action.targetFrame == nil || action.targetFrame.isMainFrame;
	NSString *scheme = u.scheme.lowercaseString;
	BOOL internal = [scheme isEqualToString:@"about"] || [scheme isEqualToString:@"blob"] || [scheme isEqualToString:@"data"] ||
		[hsOriginOf(u) isEqualToString:self.origin];
	if (mainFrame && !internal) {
		[[NSWorkspace sharedWorkspace] openURL:u];
		decisionHandler(WKNavigationActionPolicyCancel);
		return;
	}
	decisionHandler(WKNavigationActionPolicyAllow);
}

// // a response the window cannot show (a download without a[download]): the system browser opens it
- (void)webView:(WKWebView *)webView decidePolicyForNavigationResponse:(WKNavigationResponse *)response
	decisionHandler:(void (^)(WKNavigationResponsePolicy))decisionHandler {
	if (!response.canShowMIMEType && response.isForMainFrame) {
		[[NSWorkspace sharedWorkspace] openURL:response.response.URL];
		decisionHandler(WKNavigationResponsePolicyCancel);
		return;
	}
	decisionHandler(WKNavigationResponsePolicyAllow);
}

// // target=_blank / window.open: a single window, so it opens in the system browser
- (WKWebView *)webView:(WKWebView *)webView createWebViewWithConfiguration:(WKWebViewConfiguration *)configuration
	forNavigationAction:(WKNavigationAction *)action windowFeatures:(WKWindowFeatures *)features {
	if (action.request.URL != nil) [[NSWorkspace sharedWorkspace] openURL:action.request.URL];
	return nil;
}

- (NSAlert *)alertWith:(NSString *)message {
	NSAlert *a = [NSAlert new];
	a.messageText = @"HobStack";
	a.informativeText = message;
	return a;
}

- (void)webView:(WKWebView *)webView runJavaScriptAlertPanelWithMessage:(NSString *)message
	initiatedByFrame:(WKFrameInfo *)frame completionHandler:(void (^)(void))completionHandler {
	NSAlert *a = [self alertWith:message];
	[a addButtonWithTitle:@"OK"];
	[a beginSheetModalForWindow:self.window completionHandler:^(NSModalResponse r) { completionHandler(); }];
}

// // without this method confirm() returns false without asking (Delete, Mark all done, Quit)
- (void)webView:(WKWebView *)webView runJavaScriptConfirmPanelWithMessage:(NSString *)message
	initiatedByFrame:(WKFrameInfo *)frame completionHandler:(void (^)(BOOL))completionHandler {
	NSAlert *a = [self alertWith:message];
	[a addButtonWithTitle:@"OK"];
	[a addButtonWithTitle:@"Cancel"];
	[a beginSheetModalForWindow:self.window completionHandler:^(NSModalResponse r) {
		completionHandler(r == NSAlertFirstButtonReturn);
	}];
}

- (void)webView:(WKWebView *)webView runJavaScriptTextInputPanelWithPrompt:(NSString *)prompt
	defaultText:(NSString *)defaultText initiatedByFrame:(WKFrameInfo *)frame
	completionHandler:(void (^)(NSString *))completionHandler {
	NSAlert *a = [self alertWith:prompt];
	NSTextField *field = [[NSTextField alloc] initWithFrame:NSMakeRect(0, 0, 280, 24)];
	field.stringValue = defaultText ?: @"";
	a.accessoryView = field;
	[a addButtonWithTitle:@"OK"];
	[a addButtonWithTitle:@"Cancel"];
	[a beginSheetModalForWindow:self.window completionHandler:^(NSModalResponse r) {
		completionHandler(r == NSAlertFirstButtonReturn ? field.stringValue : nil);
	}];
}

// // <input type=file>: without this method Attach files / Upload do nothing
- (void)webView:(WKWebView *)webView runOpenPanelWithParameters:(WKOpenPanelParameters *)parameters
	initiatedByFrame:(WKFrameInfo *)frame completionHandler:(void (^)(NSArray<NSURL *> *))completionHandler {
	NSOpenPanel *p = [NSOpenPanel openPanel];
	p.allowsMultipleSelection = parameters.allowsMultipleSelection;
	p.canChooseFiles = YES;
	if (@available(macOS 10.13.4, *)) p.canChooseDirectories = parameters.allowsDirectories;
	[p beginSheetModalForWindow:self.window completionHandler:^(NSModalResponse r) {
		completionHandler(r == NSModalResponseOK ? p.URLs : nil);
	}];
}
@end

// // HSAppDelegate: click on the Dock icon / HobStack.app opened again while running = show the window;
// // Quit from the Dock / logout = clean shutdown through Go (NSTerminateLater, the answer in hsStopApp).
@interface HSAppDelegate : NSObject <NSApplicationDelegate>
@end
static HSWindowCtl *hsCtl;

@implementation HSAppDelegate
- (void)applicationDidBecomeActive:(NSNotification *)n { [hsCtl makeKey]; }
- (BOOL)applicationShouldHandleReopen:(NSApplication *)sender hasVisibleWindows:(BOOL)flag {
	goWindowReopen();
	return NO;
}
- (NSApplicationTerminateReply)applicationShouldTerminate:(NSApplication *)sender {
	hsTerminating = 1;
	goAppTerminate();
	return NSTerminateLater;
}
@end

static HSAppDelegate *hsDelegate; // NSApp.delegate is weak: we keep it

// // hsInstallAppDelegate: on the main thread, before [NSApp run]
static void hsInstallAppDelegate(void) {
	[NSApplication sharedApplication];
	hsDelegate = [HSAppDelegate new];
	NSApp.delegate = hsDelegate;
}

// // hsSetDockIcon: the Dock / Cmd+Tab icon when the binary runs outside HobStack.app (local build, tar.gz);
// // in the bundle macOS takes it from Info.plist (hobstack.icns). Drawn with a ~10% margin, like macOS icons.
static void hsSetDockIcon(const void *data, int n) {
	if ([[[NSBundle mainBundle] bundlePath] hasSuffix:@".app"]) return;
	NSImage *src = [[NSImage alloc] initWithData:[NSData dataWithBytes:data length:n]];
	if (src == nil) return;
	NSImage *icon = [NSImage imageWithSize:NSMakeSize(512, 512) flipped:NO drawingHandler:^BOOL(NSRect r) {
		[src drawInRect:NSInsetRect(r, 50, 50)];
		return YES;
	}];
	NSApp.applicationIconImage = icon;
}

// // hash: the fragment to open in the already loaded window ("#/p/3", checked in Go by windowHash; "" = nothing)
static void hsShowWindow(const char *url, const char *origin, const char *hash, double x, double y, double w, double h, double zoom) {
	NSString *u = [NSString stringWithUTF8String:url]; // copies, before dispatch (C.free after the call)
	NSString *o = [NSString stringWithUTF8String:origin];
	NSString *hs = [NSString stringWithUTF8String:hash];
	dispatch_async(dispatch_get_main_queue(), ^{
		if (hsCtl == nil) hsCtl = [HSWindowCtl new];
		BOOL loaded = hsCtl.window != nil;
		hsCtl.origin = o;
		NSRect frame = [hsCtl initialFrameX:x y:y w:w h:h];
		[hsCtl showURL:u frame:frame zoom:zoom];
		if (loaded && hs.length > 0) {
			[hsCtl.web evaluateJavaScript:[NSString stringWithFormat:@"location.hash='%@'", hs] completionHandler:nil];
		}
	});
}

static int hsWindowVisible(void) { return hsVisible; }

// // hsTerminatePending: 1 if the shutdown comes from applicationShouldTerminate (hsStopApp then answers YES)
int hsTerminatePending(void) { return hsTerminating; }

// // hsReplyTerminate: the answer to NSTerminateLater (the app exits); on the main thread.
void hsReplyTerminate(void) {
	dispatch_async(dispatch_get_main_queue(), ^{ [NSApp replyToApplicationShouldTerminate:YES]; });
}
*/
import "C"

import (
	_ "embed"
	"net/url"
	"sync"
	"unsafe"

	"hobstack/internal/appprefs"
)

// // windowHooks: main sets them before the first showWindow.
var windowHooks struct {
	sync.Mutex
	root   string // data folder (app.json: size, position, zoom)
	reopen func() // click on the Dock / HobStack.app opened again
}

func windowAvailable() (bool, string) { return true, "" }

// // installAppDelegate: from runMenuBar, on the main thread, before the Cocoa loop.
func installAppDelegate() {
	C.hsInstallAppDelegate()
	C.hsSetDockIcon(unsafe.Pointer(&dockIconPNG[0]), C.int(len(dockIconPNG)))
}

//go:embed dockicon.png
var dockIconPNG []byte

// // showWindow creates the window (the first time) or brings it to the front; with a fragment ("#/p/3") the already open window
// // switches to it. Safe from any goroutine.
func showWindow(rawURL string) {
	windowHooks.Lock()
	root := windowHooks.root
	windowHooks.Unlock()
	var p appprefs.Prefs
	if root != "" {
		p = appprefs.Load(root)
	}
	var x, y, w, h float64
	if p.Frame != nil {
		x, y, w, h = p.Frame.X, p.Frame.Y, p.Frame.W, p.Frame.H
	}
	origin := ""
	if u, err := url.Parse(rawURL); err == nil {
		origin = u.Scheme + "://" + u.Host
	}
	cu, co, ch := C.CString(rawURL), C.CString(origin), C.CString(windowHash(rawURL))
	defer C.free(unsafe.Pointer(cu))
	defer C.free(unsafe.Pointer(co))
	defer C.free(unsafe.Pointer(ch))
	C.hsShowWindow(cu, co, ch, C.double(x), C.double(y), C.double(w), C.double(h), C.double(clampZoom(p.Zoom)))
}

// // windowOpen: the window is on screen (for the restart after an update: we reopen it).
func windowOpen() bool { return C.hsWindowVisible() == 1 }

// // closeWindow: Windows only (WebView2 holds the data folder); on macOS the new process reopens it directly.
func closeWindow() {}

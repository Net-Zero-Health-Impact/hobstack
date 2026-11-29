//go:build darwin && cgo

package main

// Folders and files opened in Finder from HobStack (chat links, Show in Finder): directly from the app,
// through NSWorkspace, after HobStack yields the front position to Finder (yieldActivationToApplication, macOS 14+).
// With `open` started from the background, Finder became active, but its window stayed under the HobStack window.

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Cocoa
#import <Cocoa/Cocoa.h>
#include <stdlib.h>

static void hsFinderOpen(const char *p, int reveal) {
	NSString *path = [NSString stringWithUTF8String:p]; // the copy, before dispatch (C.free after the call)
	dispatch_async(dispatch_get_main_queue(), ^{
		NSURL *u = [NSURL fileURLWithPath:path];
		if (@available(macOS 14.0, *)) {
			[NSApp yieldActivationToApplicationWithBundleIdentifier:@"com.apple.finder"];
		}
		NSWorkspace *ws = [NSWorkspace sharedWorkspace];
		if (reveal) {
			[ws activateFileViewerSelectingURLs:@[u]];
			return;
		}
		NSURL *finder = [ws URLForApplicationWithBundleIdentifier:@"com.apple.finder"];
		NSWorkspaceOpenConfiguration *c = [NSWorkspaceOpenConfiguration configuration];
		c.activates = YES;
		if (finder != nil) {
			[ws openURLs:@[u] withApplicationAtURL:finder configuration:c completionHandler:nil];
		} else {
			[ws openURL:u configuration:c completionHandler:nil];
		}
	});
}
*/
import "C"

import (
	"os"
	"unsafe"

	"hobstack/internal/opener"
)

func init() {
	opener.Native = func(path string, reveal bool) error {
		if _, err := os.Stat(path); err != nil {
			return err // like `open`: a path that does not exist is an error, not an empty window
		}
		cp := C.CString(path)
		defer C.free(unsafe.Pointer(cp))
		C.hsFinderOpen(cp, C.int(map[bool]int{false: 0, true: 1}[reveal]))
		return nil
	}
}

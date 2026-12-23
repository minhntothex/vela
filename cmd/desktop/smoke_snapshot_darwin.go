//go:build darwin && production && desktop_smoke

package main

/*
#cgo CFLAGS: -x objective-c -fblocks -fobjc-arc
#cgo LDFLAGS: -framework Cocoa -framework WebKit

#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#include <stdlib.h>

// Writes a PNG of the web view's page, which needs no screen recording
// permission. Returns 1 when the file was written.
static int snapshot(void *window, const char *path) {
	NSString *target = [NSString stringWithUTF8String:path];
	dispatch_semaphore_t done = dispatch_semaphore_create(0);
	__block int written = 0;
	dispatch_async(dispatch_get_main_queue(), ^{
		WKWebView *view = [(__bridge NSWindow *)window valueForKey:@"webView"];
		[view takeSnapshotWithConfiguration:nil completionHandler:^(NSImage *image, NSError *error) {
			NSData *tiff = [image TIFFRepresentation];
			if (tiff != nil) {
				NSData *png = [[NSBitmapImageRep imageRepWithData:tiff]
					representationUsingType:NSBitmapImageFileTypePNG properties:@{}];
				written = [png writeToFile:target atomically:YES];
			}
			dispatch_semaphore_signal(done);
		}];
	});
	dispatch_semaphore_wait(done, dispatch_time(DISPATCH_TIME_NOW, 5 * NSEC_PER_SEC));
	return written;
}

// The smallest frame AppKit lets the user drag the window to. Resizes made by
// code are not held to it, so it is read and not tried.
static NSSize minimum(void *window) {
	__block NSSize size;
	dispatch_sync(dispatch_get_main_queue(), ^{
		size = [(__bridge NSWindow *)window minSize];
	});
	return size;
}
*/
import "C"

import "unsafe"

// minimumSize must not run on the main thread, which it waits for.
func minimumSize(window unsafe.Pointer) (width, height int) {
	size := C.minimum(window)
	return int(size.width), int(size.height)
}

// takePicture must not run on the main thread, which draws the picture.
func takePicture(window unsafe.Pointer, path string) bool {
	name := C.CString(path)
	defer C.free(unsafe.Pointer(name))
	return C.snapshot(window, name) == 1
}

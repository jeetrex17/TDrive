//go:build ios

package app

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Foundation -framework UIKit
#include <stdbool.h>
#include <string.h>
#include <stdlib.h>
#import <Foundation/Foundation.h>
#import <UIKit/UIKit.h>

static bool tdrivePresentShare(NSArray *items) {
    UIApplication *app = UIApplication.sharedApplication;
    if (app.applicationState == UIApplicationStateBackground) return false;
    UIWindow *window = nil;
    if ([app.delegate respondsToSelector:@selector(window)]) window = app.delegate.window;
    UIViewController *top = window.rootViewController;
    while (top.presentedViewController != nil && !top.presentedViewController.isBeingDismissed) {
        top = top.presentedViewController;
    }
    if (top == nil) return false;
    UIActivityViewController *sheet =
        [[UIActivityViewController alloc] initWithActivityItems:items applicationActivities:nil];
    // iPad shows the sheet as a popover, which has to be anchored to something.
    UIPopoverPresentationController *popover = sheet.popoverPresentationController;
    popover.sourceView = top.view;
    popover.sourceRect = CGRectMake(CGRectGetMidX(top.view.bounds), CGRectGetMidY(top.view.bounds), 0, 0);
    popover.permittedArrowDirections = 0;
    [top presentViewController:sheet animated:YES completion:nil];
    // UIKit refuses a presentation silently; only an accepted one has a presenter.
    bool shown = sheet.presentingViewController != nil;
#if !__has_feature(objc_arc)
    [sheet release];
#endif
    return shown;
}

static bool tdriveShareFiles(const char *paths) {
    @autoreleasepool {
        NSData *json = [NSData dataWithBytes:paths length:strlen(paths)];
        NSArray *names = [NSJSONSerialization JSONObjectWithData:json options:0 error:nil];
        NSMutableArray *items = [NSMutableArray array];
        for (NSString *name in names) [items addObject:[NSURL fileURLWithPath:name]];
        if (items.count == 0) return false;
        if (NSThread.isMainThread) return tdrivePresentShare(items);
        __block bool shown = false;
        dispatch_sync(dispatch_get_main_queue(), ^{ shown = tdrivePresentShare(items); });
        return shown;
    }
}
*/
import "C"

import (
	"encoding/json"
	"errors"
	"unsafe"
)

// shareFilesNative opens one share sheet for every path and reports whether it
// came up. Wails' own Share takes a single URL and does not say.
func shareFilesNative(paths []string) error {
	payload, err := json.Marshal(paths)
	if err != nil {
		return err
	}
	text := C.CString(string(payload))
	defer C.free(unsafe.Pointer(text))
	if !C.tdriveShareFiles(text) {
		return errors.New("the share sheet could not open")
	}
	return nil
}

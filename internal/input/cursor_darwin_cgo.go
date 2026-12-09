//go:build darwin && cgo

package input

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework AppKit -framework Foundation

#import <AppKit/AppKit.h>
#import <dispatch/dispatch.h>

static void linzhuoMacUnhideCursor(void) {
    dispatch_async(dispatch_get_main_queue(), ^{
        [NSCursor setHiddenUntilMouseMoves:NO];
    });
}
*/
import "C"

func macUnhideCursor() {
	C.linzhuoMacUnhideCursor()
}

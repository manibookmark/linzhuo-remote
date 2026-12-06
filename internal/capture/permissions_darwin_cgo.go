//go:build darwin && cgo

package capture

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework CoreGraphics -framework ApplicationServices -framework Foundation

#import <CoreGraphics/CoreGraphics.h>
#import <ApplicationServices/ApplicationServices.h>
#import <Foundation/Foundation.h>
#include <unistd.h>

static int linzhuoPreflightScreenCG(void) {
    return CGPreflightScreenCaptureAccess() ? 1 : 0;
}

// Passive cross-check that never triggers a TCC prompt: on macOS 10.15+,
// kCGWindowName is omitted for other normal GUI apps unless Screen Recording
// is actually granted to this binary (catches stale TCC entries after ad-hoc
// auto-updates). Returns 1=confirmed granted, 0=confirmed denied, -1=inconclusive.
static int linzhuoWindowListScreenProbe(void) {
    CFArrayRef list = CGWindowListCopyWindowInfo(
        kCGWindowListOptionOnScreenOnly | kCGWindowListExcludeDesktopElements,
        kCGNullWindowID
    );
    if (!list) {
        return -1;
    }
    pid_t selfPID = getpid();
    int sawOtherWindow = 0;
    int sawOtherTitle = 0;
    CFIndex count = CFArrayGetCount(list);
    for (CFIndex i = 0; i < count; i++) {
        CFDictionaryRef info = (CFDictionaryRef)CFArrayGetValueAtIndex(list, i);
        if (!info) continue;
        CFNumberRef layerNum = (CFNumberRef)CFDictionaryGetValue(info, kCGWindowLayer);
        int layer = 0;
        if (layerNum) {
            CFNumberGetValue(layerNum, kCFNumberIntType, &layer);
        }
        if (layer != 0) continue;
        CFNumberRef pidNum = (CFNumberRef)CFDictionaryGetValue(info, kCGWindowOwnerPID);
        pid_t pid = 0;
        if (pidNum) {
            CFNumberGetValue(pidNum, kCFNumberIntType, &pid);
        }
        if (pid == 0 || pid == selfPID) continue;
        CFStringRef owner = (CFStringRef)CFDictionaryGetValue(info, kCGWindowOwnerName);
        if (owner && (
            CFStringCompare(owner, CFSTR("Window Server"), 0) == kCFCompareEqualTo ||
            CFStringCompare(owner, CFSTR("Dock"), 0) == kCFCompareEqualTo ||
            CFStringCompare(owner, CFSTR("Control Center"), 0) == kCFCompareEqualTo ||
            CFStringCompare(owner, CFSTR("SystemUIServer"), 0) == kCFCompareEqualTo)) {
            continue;
        }
        sawOtherWindow = 1;
        CFStringRef name = (CFStringRef)CFDictionaryGetValue(info, kCGWindowName);
        if (name && CFStringGetLength(name) > 0) {
            sawOtherTitle = 1;
            break;
        }
    }
    CFRelease(list);
    if (sawOtherTitle) return 1;
    if (sawOtherWindow) return 0;
    return -1;
}

static int linzhuoPreflightAccessAX(void) {
    return AXIsProcessTrusted() ? 1 : 0;
}

static int linzhuoPreflightAccessPost(void) {
    return CGPreflightPostEventAccess() ? 1 : 0;
}

static int linzhuoRequestScreenPrompt(void) {
    if ([NSThread isMainThread]) {
        return CGRequestScreenCaptureAccess() ? 1 : 0;
    }
    __block int ok = 0;
    dispatch_async(dispatch_get_main_queue(), ^{
        ok = CGRequestScreenCaptureAccess() ? 1 : 0;
    });
    return ok;
}

static int linzhuoRequestAccessPrompt(void) {
    void (^prompt)(void) = ^{
        NSDictionary *opts = @{ (__bridge id)kAXTrustedCheckOptionPrompt : @YES };
        AXIsProcessTrustedWithOptions((__bridge CFDictionaryRef)opts);
    };
    if ([NSThread isMainThread]) {
        prompt();
        return AXIsProcessTrusted() ? 1 : 0;
    }
    dispatch_async(dispatch_get_main_queue(), prompt);
    return AXIsProcessTrusted() ? 1 : 0;
}
*/
import "C"
import (
	"fmt"
	"sync/atomic"
)

var screenPendingRestart atomic.Bool

// PlatformPermissions reports live macOS Screen Recording and Accessibility grants.
// Note:
//   - AXIsProcessTrusted() queries tccd live without requiring an app restart,
//     whereas CGPreflightPostEventAccess() is cached per-process until restart
//     (and Accessibility grants PostEvent). So accessOK must rely on AXIsProcessTrusted().
//   - CGPreflightScreenCaptureAccess() is also cached per-process on macOS 12+;
//     if our passive window-title probe (winProbe == 1) succeeds live, Screen Recording
//     is genuinely active even if CGPreflightScreenCaptureAccess() cached false.
func PlatformPermissions() (screenOK, accessOK bool) {
	cgScreen := C.linzhuoPreflightScreenCG() != 0
	winProbe := int(C.linzhuoWindowListScreenProbe())
	screenOK = (winProbe == 1) || (cgScreen && winProbe != 0)
	if screenOK {
		screenPendingRestart.Store(false)
	}
	accessOK = C.linzhuoPreflightAccessAX() != 0
	return screenOK, accessOK
}

// ScreenPermissionPendingRestart reports whether a fresh-process probe confirmed
// Screen Recording is already checked in System Settings and only needs an app relaunch.
func ScreenPermissionPendingRestart() bool {
	return screenPendingRestart.Load()
}

// SetScreenPermissionPendingRestart updates the pending-relaunch Screen Recording state.
func SetScreenPermissionPendingRestart(pending bool) {
	screenPendingRestart.Store(pending)
}

// PlatformPermissionsDetail returns raw macOS TCC probe values for diagnostics.
func PlatformPermissionsDetail() string {
	return fmt.Sprintf("cgScreen=%v winProbe=%d axTrusted=%v cgPost=%v",
		C.linzhuoPreflightScreenCG() != 0,
		int(C.linzhuoWindowListScreenProbe()),
		C.linzhuoPreflightAccessAX() != 0,
		C.linzhuoPreflightAccessPost() != 0,
	)
}

// RequestScreenPermission triggers macOS's native Screen Recording authorization prompt.
func RequestScreenPermission() bool {
	return C.linzhuoRequestScreenPrompt() != 0
}

// RequestAccessibilityPermission triggers macOS's native Accessibility authorization prompt.
func RequestAccessibilityPermission() bool {
	return C.linzhuoRequestAccessPrompt() != 0
}

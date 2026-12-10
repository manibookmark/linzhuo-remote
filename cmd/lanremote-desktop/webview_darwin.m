//go:build darwin && cgo

#import <AppKit/AppKit.h>
#import <WebKit/WebKit.h>
#import <CoreGraphics/CoreGraphics.h>
#import <ApplicationServices/ApplicationServices.h>
#import <Foundation/Foundation.h>
#include <stdatomic.h>
#include <stdlib.h>
#include <string.h>

#include "webview_darwin.h"
#include "_cgo_export.h"

static _Atomic int g_kbHookActive = 0;
static _Atomic int g_fullscreen = 0;
static _Atomic int g_macosSpaceFullscreen = 0;
static _Atomic int g_fullscreenTransitioning = 0;
static _Atomic int g_quitting = 0;
static _Atomic uint32_t g_switchHeldVK = 0;

static LinzhuoShortcutSpec g_switchPrev = { 0x25, 1, 0, 0, 1 }; // Ctrl+Cmd+Left (macOS default)
static LinzhuoShortcutSpec g_switchNext = { 0x27, 1, 0, 0, 1 }; // Ctrl+Cmd+Right (macOS default)

static CFMachPortRef g_eventTap = NULL;
static CFRunLoopSourceRef g_eventTapSource = NULL;

static uint32_t macKeyCodeToVK(uint16_t kc) {
    switch (kc) {
        case 0x00: return 'A'; case 0x01: return 'S'; case 0x02: return 'D'; case 0x03: return 'F';
        case 0x04: return 'H'; case 0x05: return 'G'; case 0x06: return 'Z'; case 0x07: return 'X';
        case 0x08: return 'C'; case 0x09: return 'V'; case 0x0b: return 'B'; case 0x0c: return 'Q';
        case 0x0d: return 'W'; case 0x0e: return 'E'; case 0x0f: return 'R'; case 0x10: return 'Y';
        case 0x11: return 'T'; case 0x12: return '1'; case 0x13: return '2'; case 0x14: return '3';
        case 0x15: return '4'; case 0x16: return '6'; case 0x17: return '5'; case 0x18: return 0xBB;
        case 0x19: return '9'; case 0x1a: return '7'; case 0x1b: return 0xBD; case 0x1c: return '8';
        case 0x1d: return '0'; case 0x1e: return 0xDD; case 0x1f: return 'O'; case 0x20: return 'U';
        case 0x21: return 0xDB; case 0x22: return 'I'; case 0x23: return 'P'; case 0x25: return 'L';
        case 0x26: return 'J'; case 0x27: return 0xDE; case 0x28: return 'K'; case 0x29: return 0xBA;
        case 0x2a: return 0xDC; case 0x2b: return 0xBC; case 0x2c: return 0xBF; case 0x2d: return 'N';
        case 0x2e: return 'M'; case 0x2f: return 0xBE; case 0x30: return 0x09; case 0x31: return 0x20;
        case 0x32: return 0xC0; case 0x35: return 0x1B;
        case 0x52: return 0x60; case 0x53: return 0x61; case 0x54: return 0x62; case 0x55: return 0x63;
        case 0x56: return 0x64; case 0x57: return 0x65; case 0x58: return 0x66; case 0x59: return 0x67;
        case 0x5b: return 0x68; case 0x5c: return 0x69;
        case 0x7a: return 0x70; case 0x78: return 0x71; case 0x63: return 0x72; case 0x76: return 0x73;
        case 0x60: return 0x74; case 0x61: return 0x75; case 0x62: return 0x76; case 0x64: return 0x77;
        case 0x65: return 0x78; case 0x6d: return 0x79; case 0x67: return 0x7A; case 0x6f: return 0x7B;
        case 0x73: return 0x24; case 0x74: return 0x21; case 0x77: return 0x23; case 0x79: return 0x22;
        case 0x7b: return 0x25; case 0x7c: return 0x27; case 0x7d: return 0x28; case 0x7e: return 0x26;
        default: return 0;
    }
}

static const char* macKeyCodeToDOMCode(uint16_t kc) {
    switch (kc) {
        case 0x30: return "Tab";
        case 0x31: return "Space";
        case 0x32: return "Backquote";
        case 0x35: return "Escape";
        case 0x0c: return "KeyQ";
        case 0x0d: return "KeyW";
        case 0x04: return "KeyH";
        case 0x2e: return "KeyM";
        case 0x76: return "F4";
        default: return NULL;
    }
}

static int shortcutMatches(LinzhuoShortcutSpec s, uint32_t vk, int ctrl, int alt, int shift, int meta) {
    return s.vk != 0 && s.vk == vk && s.ctrl == ctrl && s.alt == alt && s.shift == shift && s.meta == meta;
}

static const char* matchSwitchShortcut(uint32_t vk, int ctrl, int alt, int shift, int meta) {
    if (shortcutMatches(g_switchPrev, vk, ctrl, alt, shift, meta)) {
        return "prev";
    }
    if (shortcutMatches(g_switchNext, vk, ctrl, alt, shift, meta)) {
        return "next";
    }
    return NULL;
}

@interface LinzhuoWindow : NSWindow
@property (nonatomic, weak) WKWebView *webView;
@end

@implementation LinzhuoWindow

- (BOOL)canBecomeKeyWindow {
    return YES;
}

- (BOOL)canBecomeMainWindow {
    return YES;
}

- (void)toggleFullScreen:(id)sender {
    // Keep macOS native green-button Fullscreen Space completely independent
    // from Linzhuo's borderless remote fullscreen. Only guard against AppKit
    // attempting a Space transition while currently borderless.
    if ((self.styleMask & NSWindowStyleMaskTitled) == 0) {
        return;
    }
    [super toggleFullScreen:sender];
}

- (BOOL)performKeyEquivalent:(NSEvent *)event {
    NSEventModifierFlags flags = [event modifierFlags];
    int ctrl = (flags & NSEventModifierFlagControl) != 0;
    int alt = (flags & NSEventModifierFlagOption) != 0;
    int shift = (flags & NSEventModifierFlagShift) != 0;
    int meta = (flags & NSEventModifierFlagCommand) != 0;
    uint16_t kc = [event keyCode];

    // Always forward Cmd combinations paired with Ctrl or Option (e.g. Ctrl+Cmd+F,
    // Ctrl+Cmd+Esc, or custom user shortcuts) directly to WKWebView without AppKit
    // beep, even when keyboard capture is inactive or while recording shortcuts.
    if (meta && (ctrl || alt)) {
        if (self.webView) {
            [self.webView keyDown:event];
            return YES;
        }
    }

    // When actively controlling a remote desktop, do not let AppKit's Edit/Window/App
    // menu steal Cmd+C/V/Q/W/H/M/A/Z — deliver directly to WKWebView JS handlers instead.
    if (atomic_load(&g_kbHookActive)) {
        // Never swallow F8 or F11 escape hatches.
        if (kc == 0x64 || kc == 0x67) {
            return [super performKeyEquivalent:event];
        }
        uint32_t vk = macKeyCodeToVK(kc);
        const char *dir = matchSwitchShortcut(vk, ctrl, alt, shift, meta);
        if (dir) {
            if (![event isARepeat]) {
                linzhuoGoSwitchSession((char *)dir);
            }
            return YES;
        }
        if (self.webView) {
            [self.webView keyDown:event];
            return YES;
        }
    }
    return [super performKeyEquivalent:event];
}

@end

@interface LinzhuoAppController : NSObject <NSApplicationDelegate, NSWindowDelegate, WKUIDelegate, WKNavigationDelegate, WKScriptMessageHandler, WKDownloadDelegate>
@property (nonatomic, strong) LinzhuoWindow *window;
@property (nonatomic, strong) WKWebView *webView;
@property (nonatomic, strong) NSStatusItem *statusItem;
@property (nonatomic, strong) id localKeyMonitor;
@property (nonatomic, assign) NSRect savedFrame;
@property (nonatomic, assign) NSWindowStyleMask savedStyle;
@property (nonatomic, strong) NSMutableDictionary<NSValue *, NSString *> *downloadPaths;
@end

static LinzhuoAppController *g_controller = nil;

static CGEventRef linzhuoEventTapCallback(CGEventTapProxy proxy, CGEventType type, CGEventRef event, void *refcon) {
    (void)proxy;
    (void)refcon;
    if (type == kCGEventTapDisabledByTimeout || type == kCGEventTapDisabledByUserInput) {
        if (g_eventTap) {
            CGEventTapEnable(g_eventTap, true);
        }
        return event;
    }
    if (!atomic_load(&g_kbHookActive) || !g_controller || ![NSApp isActive]) {
        return event;
    }
    if (type != kCGEventKeyDown && type != kCGEventKeyUp) {
        return event;
    }
    uint16_t kc = (uint16_t)CGEventGetIntegerValueField(event, kCGKeyboardEventKeycode);
    CGEventFlags flags = CGEventGetFlags(event);
    int ctrl = (flags & kCGEventFlagMaskControl) != 0;
    int alt = (flags & kCGEventFlagMaskAlternate) != 0;
    int shift = (flags & kCGEventFlagMaskShift) != 0;
    int meta = (flags & kCGEventFlagMaskCommand) != 0;
    // Never intercept F8, F11, or macOS Ctrl+Cmd+F / Ctrl+Cmd+Esc escape hatches.
    if (kc == 0x64 || kc == 0x67 || ((kc == 0x03 || kc == 0x35) && ctrl && meta && !alt && !shift)) {
        return event;
    }
    int down = (type == kCGEventKeyDown);

    uint32_t vk = macKeyCodeToVK(kc);
    if (!down && vk != 0 && atomic_load(&g_switchHeldVK) == vk) {
        atomic_store(&g_switchHeldVK, 0);
        return NULL;
    }
    const char *dir = matchSwitchShortcut(vk, ctrl, alt, shift, meta);
    if (dir) {
        if (down) {
            uint32_t prevHeld = atomic_exchange(&g_switchHeldVK, vk);
            if (prevHeld != vk) {
                linzhuoGoSwitchSession((char *)dir);
            }
        }
        return NULL;
    }

    // Intercept macOS global shortcuts (Cmd+Tab, Cmd+Space, Cmd+`, Option+Tab, Cmd+Q/W/H/M)
    // so they are forwarded into the remote desktop instead of switching away locally.
    int intercept = 0;
    if (kc == 0x30 && (meta || alt)) intercept = 1;           // Cmd+Tab / Option+Tab
    else if (kc == 0x31 && meta) intercept = 1;               // Cmd+Space (Spotlight)
    else if (kc == 0x32 && meta) intercept = 1;               // Cmd+`
    else if ((kc == 0x0c || kc == 0x0d || kc == 0x04 || kc == 0x2e) && meta && !ctrl && !alt && !shift) intercept = 1; // Cmd+Q/W/H/M
    else if (kc == 0x76 && alt) intercept = 1;                // Option+F4

    if (intercept) {
        const char *domCode = macKeyCodeToDOMCode(kc);
        if (domCode) {
            linzhuoGoNativeKey((char *)domCode, down);
            return NULL;
        }
    }
    return event;
}

static void ensureMacEventTap(void) {
    if (g_eventTap != NULL) {
        CGEventTapEnable(g_eventTap, true);
        return;
    }
    if (!AXIsProcessTrusted() && !CGPreflightPostEventAccess()) {
        return;
    }
    CGEventMask mask = CGEventMaskBit(kCGEventKeyDown) | CGEventMaskBit(kCGEventKeyUp);
    CFMachPortRef tap = CGEventTapCreate(
        kCGSessionEventTap,
        kCGHeadInsertEventTap,
        kCGEventTapOptionDefault,
        mask,
        linzhuoEventTapCallback,
        NULL
    );
    if (!tap) {
        return;
    }
    CFRunLoopSourceRef src = CFMachPortCreateRunLoopSource(kCFAllocatorDefault, tap, 0);
    if (!src) {
        CFRelease(tap);
        return;
    }
    CFRunLoopAddSource(CFRunLoopGetMain(), src, kCFRunLoopCommonModes);
    CGEventTapEnable(tap, true);
    g_eventTap = tap;
    g_eventTapSource = src;
}

static void teardownMacEventTap(void) {
    if (g_eventTap) {
        CGEventTapEnable(g_eventTap, false);
        if (g_eventTapSource) {
            CFRunLoopRemoveSource(CFRunLoopGetMain(), g_eventTapSource, kCFRunLoopCommonModes);
            CFRelease(g_eventTapSource);
            g_eventTapSource = NULL;
        }
        CFRelease(g_eventTap);
        g_eventTap = NULL;
    }
}

@implementation LinzhuoAppController

- (instancetype)init {
    self = [super init];
    if (self) {
        _downloadPaths = [NSMutableDictionary dictionary];
    }
    return self;
}

- (void)setupMainMenu {
    NSMenu *mainMenu = [[NSMenu alloc] init];

    // App menu
    NSMenuItem *appItem = [[NSMenuItem alloc] init];
    NSMenu *appMenu = [[NSMenu alloc] initWithTitle:@"邻桌 Linzhuo"];
    [appMenu addItemWithTitle:@"打开邻桌" action:@selector(showMainWindow:) keyEquivalent:@""];
    [appMenu addItem:[NSMenuItem separatorItem]];
    NSMenuItem *hideItem = [[NSMenuItem alloc] initWithTitle:@"隐藏邻桌" action:@selector(hide:) keyEquivalent:@"h"];
    [appMenu addItem:hideItem];
    [appMenu addItem:[NSMenuItem separatorItem]];
    NSMenuItem *quitItem = [[NSMenuItem alloc] initWithTitle:@"退出邻桌" action:@selector(quitMenuClicked:) keyEquivalent:@"q"];
    quitItem.target = self;
    [appMenu addItem:quitItem];
    appItem.submenu = appMenu;
    [mainMenu addItem:appItem];

    // Edit menu so Cmd+C / Cmd+V / Cmd+X / Cmd+A / Cmd+Z work natively in text inputs.
    NSMenuItem *editItem = [[NSMenuItem alloc] init];
    NSMenu *editMenu = [[NSMenu alloc] initWithTitle:@"编辑"];
    [editMenu addItemWithTitle:@"撤销" action:@selector(undo:) keyEquivalent:@"z"];
    [editMenu addItemWithTitle:@"重做" action:@selector(redo:) keyEquivalent:@"Z"];
    [editMenu addItem:[NSMenuItem separatorItem]];
    [editMenu addItemWithTitle:@"剪切" action:@selector(cut:) keyEquivalent:@"x"];
    [editMenu addItemWithTitle:@"拷贝" action:@selector(copy:) keyEquivalent:@"c"];
    [editMenu addItemWithTitle:@"粘贴" action:@selector(paste:) keyEquivalent:@"v"];
    [editMenu addItemWithTitle:@"全选" action:@selector(selectAll:) keyEquivalent:@"a"];
    editItem.submenu = editMenu;
    [mainMenu addItem:editItem];

    [NSApp setMainMenu:mainMenu];
}

- (void)setupStatusBarWithIcon:(NSImage *)icon {
    self.statusItem = [[NSStatusBar systemStatusBar] statusItemWithLength:NSSquareStatusItemLength];
    if (icon) {
        NSImage *barIcon = [icon copy];
        barIcon.size = NSMakeSize(18, 18);
        barIcon.template = NO;
        self.statusItem.button.image = barIcon;
    } else {
        self.statusItem.button.title = @"邻";
    }
    self.statusItem.button.toolTip = @"邻桌 Linzhuo";

    NSMenu *menu = [[NSMenu alloc] init];
    NSMenuItem *openItem = [[NSMenuItem alloc] initWithTitle:@"打开邻桌" action:@selector(showMainWindow:) keyEquivalent:@""];
    openItem.target = self;
    [menu addItem:openItem];
    [menu addItem:[NSMenuItem separatorItem]];
    NSMenuItem *quitItem = [[NSMenuItem alloc] initWithTitle:@"退出邻桌" action:@selector(quitMenuClicked:) keyEquivalent:@""];
    quitItem.target = self;
    [menu addItem:quitItem];
    self.statusItem.menu = menu;
}

- (void)layoutTrafficLights {
    if (!self.window || atomic_load(&g_fullscreen) || atomic_load(&g_macosSpaceFullscreen) ||
        ((self.window.styleMask & NSWindowStyleMaskFullScreen) != 0)) {
        return;
    }
    NSButton *closeBtn = [self.window standardWindowButton:NSWindowCloseButton];
    NSButton *miniBtn = [self.window standardWindowButton:NSWindowMiniaturizeButton];
    NSButton *zoomBtn = [self.window standardWindowButton:NSWindowZoomButton];
    if (!closeBtn || !miniBtn || !zoomBtn) {
        return;
    }
    NSView *container = closeBtn.superview;
    if (!container) {
        return;
    }
    CGFloat containerH = container.bounds.size.height;
    if (containerH <= 0) {
        return;
    }
    // Center traffic lights vertically inside the 38px custom macOS topbar (center = 19pt from top),
    // clamped safely inside the native titlebar view so buttons never clip on any macOS version.
    CGFloat bh = closeBtn.frame.size.height;
    if (bh <= 0) {
        bh = 12.0;
    }
    CGFloat desiredTop = 19.0 - (bh / 2.0);
    CGFloat maxTop = fmax(2.0, containerH - bh - 2.0);
    CGFloat topOffset = fmax(2.0, fmin(desiredTop, maxTop));
    CGFloat y = container.isFlipped ? topOffset : (containerH - topOffset - bh);

    NSButton *buttons[3] = { closeBtn, miniBtn, zoomBtn };
    CGFloat x = 14.0;
    for (int i = 0; i < 3; i++) {
        NSRect f = buttons[i].frame;
        f.origin.x = x;
        f.origin.y = y;
        buttons[i].frame = f;
        x += 20.0;
    }
}

- (void)scheduleLayoutTrafficLights {
    [self layoutTrafficLights];
    __weak LinzhuoAppController *weakSelf = self;
    dispatch_async(dispatch_get_main_queue(), ^{
        [weakSelf layoutTrafficLights];
    });
}

- (void)showMainWindow:(id)sender {
    (void)sender;
    if (!self.window) {
        return;
    }
    if ([self.window isMiniaturized]) {
        [self.window deminiaturize:nil];
    }
    [self.window makeKeyAndOrderFront:nil];
    [self scheduleLayoutTrafficLights];
    [NSApp activateIgnoringOtherApps:YES];
}

- (void)hideMainWindow {
    if (atomic_load(&g_fullscreen)) {
        [self setNativeFullscreen:NO];
    }
    if (self.window) {
        [self.window orderOut:nil];
    }
}

- (void)quitMenuClicked:(id)sender {
    (void)sender;
    [self performCleanQuit];
}

- (void)performCleanQuit {
    if (atomic_exchange(&g_quitting, 1)) {
        return;
    }
    if (atomic_load(&g_fullscreen)) {
        [self setNativeFullscreen:NO];
    }
    teardownMacEventTap();
    if (self.localKeyMonitor) {
        [NSEvent removeMonitor:self.localKeyMonitor];
        self.localKeyMonitor = nil;
    }
    if (self.statusItem) {
        [[NSStatusBar systemStatusBar] removeStatusItem:self.statusItem];
        self.statusItem = nil;
    }
    [NSApp stop:nil];
    // Post a dummy event so [NSApp run] wakes up and returns cleanly.
    NSEvent *ev = [NSEvent otherEventWithType:NSEventTypeApplicationDefined
                                     location:NSZeroPoint
                                modifierFlags:0
                                    timestamp:0
                                 windowNumber:0
                                      context:nil
                                      subtype:0
                                        data1:0
                                        data2:0];
    if (ev) {
        [NSApp postEvent:ev atStart:YES];
    }
}

- (void)syncPointerToWebView {
    if (!self.window || !self.webView) {
        return;
    }
    NSPoint screenPt = [NSEvent mouseLocation];
    NSPoint winPt = [self.window convertPointFromScreen:screenPt];
    NSPoint viewPt = [self.webView convertPoint:winPt fromView:nil];
    NSRect bounds = self.webView.bounds;
    if (bounds.size.width <= 0 || bounds.size.height <= 0) {
        return;
    }
    CGFloat cssX = viewPt.x;
    CGFloat cssY = self.webView.isFlipped ? viewPt.y : (bounds.size.height - viewPt.y);
    if (cssX < 0 || cssX > bounds.size.width || cssY < 0 || cssY > bounds.size.height) {
        return;
    }
    NSString *js = [NSString stringWithFormat:
        @"window.__linzhuoNativePointerSync && window.__linzhuoNativePointerSync(%.2f, %.2f)",
        (double)cssX, (double)cssY];
    [self.webView evaluateJavaScript:js completionHandler:nil];
}

- (BOOL)setNativeFullscreen:(BOOL)active {
    if (!self.window) {
        return NO;
    }
    BOOL inMacSpace = (self.window.styleMask & NSWindowStyleMaskFullScreen) != 0;
    if (active) {
        if (inMacSpace) {
            // Already inside a native macOS Fullscreen Space: keep AppKit's Space
            // intact (never strip NSWindowStyleMaskFullScreen) and let CSS hide
            // the topbar cleanly.
            atomic_store(&g_fullscreen, 1);
            self.window.acceptsMouseMovedEvents = YES;
            [self.window makeKeyAndOrderFront:nil];
            if (self.webView) {
                [self.window makeFirstResponder:self.webView];
                [self.window invalidateCursorRectsForView:self.webView];
                __weak LinzhuoAppController *weakSelf = self;
                dispatch_after(dispatch_time(DISPATCH_TIME_NOW, (int64_t)(80 * NSEC_PER_MSEC)), dispatch_get_main_queue(), ^{
                    LinzhuoAppController *strong = weakSelf;
                    if (!strong || !strong.window || !atomic_load(&g_fullscreen)) {
                        return;
                    }
                    [strong syncPointerToWebView];
                });
            }
            return YES;
        }
        if (atomic_load(&g_fullscreen)) {
            return YES;
        }
        atomic_fetch_add(&g_fullscreenTransitioning, 1);
        self.savedFrame = self.window.frame;
        self.savedStyle = self.window.styleMask;
        NSScreen *scr = self.window.screen ?: [NSScreen mainScreen];
        NSRect fullFrame = scr ? scr.frame : self.window.frame;
        atomic_store(&g_fullscreen, 1);
        [NSAnimationContext beginGrouping];
        [[NSAnimationContext currentContext] setDuration:0.0];
        [[NSAnimationContext currentContext] setAllowsImplicitAnimation:NO];
        [NSApp setPresentationOptions:NSApplicationPresentationAutoHideMenuBar | NSApplicationPresentationAutoHideDock];
        self.window.hasShadow = NO;
        [self.window setStyleMask:NSWindowStyleMaskBorderless];
        [self.window setFrame:fullFrame display:YES animate:NO];
        [NSAnimationContext endGrouping];
        self.window.acceptsMouseMovedEvents = YES;
        [self.window makeKeyAndOrderFront:nil];
        if (self.webView) {
            [self.window makeFirstResponder:self.webView];
            [self.window invalidateCursorRectsForView:self.webView];
        }
        // Re-assert mouse tracking, focus, and cursor rects on the next RunLoop
        // turn after AppKit finishes replacing NSThemeFrame, then sync the live
        // cursor position once JS has applied fullscreen layout & capture.
        __weak LinzhuoAppController *weakSelf = self;
        dispatch_async(dispatch_get_main_queue(), ^{
            atomic_fetch_sub(&g_fullscreenTransitioning, 1);
            LinzhuoAppController *strong = weakSelf;
            if (!strong || !strong.window || !atomic_load(&g_fullscreen)) {
                return;
            }
            strong.window.acceptsMouseMovedEvents = YES;
            if (!strong.window.isKeyWindow) {
                [strong.window makeKeyAndOrderFront:nil];
            }
            if (strong.webView) {
                if (strong.window.firstResponder != strong.webView) {
                    [strong.window makeFirstResponder:strong.webView];
                }
                [strong.window invalidateCursorRectsForView:strong.webView];
            }
        });
        dispatch_after(dispatch_time(DISPATCH_TIME_NOW, (int64_t)(80 * NSEC_PER_MSEC)), dispatch_get_main_queue(), ^{
            LinzhuoAppController *strong = weakSelf;
            if (!strong || !strong.window || !atomic_load(&g_fullscreen)) {
                return;
            }
            [strong syncPointerToWebView];
        });
        return YES;
    } else {
        atomic_store(&g_fullscreen, 0);
        if (inMacSpace) {
            // Leaving Linzhuo's borderless/topbar-hidden state inside a macOS Space
            // must NOT kick the user out of their native macOS Fullscreen Space.
            self.window.acceptsMouseMovedEvents = YES;
            if (self.webView) {
                [self.window invalidateCursorRectsForView:self.webView];
            }
            [[NSCursor arrowCursor] set];
            return YES;
        }
        if (self.window.styleMask == NSWindowStyleMaskBorderless || !NSIsEmptyRect(self.savedFrame)) {
            atomic_fetch_add(&g_fullscreenTransitioning, 1);
            [NSAnimationContext beginGrouping];
            [[NSAnimationContext currentContext] setDuration:0.0];
            [[NSAnimationContext currentContext] setAllowsImplicitAnimation:NO];
            [NSApp setPresentationOptions:NSApplicationPresentationDefault];
            NSWindowStyleMask restoreMask = self.savedStyle != 0 ? (self.savedStyle & ~NSWindowStyleMaskFullScreen) :
                (NSWindowStyleMaskTitled | NSWindowStyleMaskClosable | NSWindowStyleMaskMiniaturizable | NSWindowStyleMaskResizable | NSWindowStyleMaskFullSizeContentView);
            [self.window setStyleMask:restoreMask];
            self.window.hasShadow = YES;
            self.window.titlebarAppearsTransparent = YES;
            self.window.titleVisibility = NSWindowTitleHidden;
            self.window.title = @"邻桌 Linzhuo";
            if (!NSIsEmptyRect(self.savedFrame)) {
                [self.window setFrame:self.savedFrame display:YES animate:NO];
                self.savedFrame = NSZeroRect;
            }
            [NSAnimationContext endGrouping];
            self.window.acceptsMouseMovedEvents = YES;
            [self.window makeKeyAndOrderFront:nil];
            if (self.webView) {
                [self.window makeFirstResponder:self.webView];
                [self.window invalidateCursorRectsForView:self.webView];
            }
            [[NSCursor arrowCursor] set];
            [self scheduleLayoutTrafficLights];
            dispatch_async(dispatch_get_main_queue(), ^{
                atomic_fetch_sub(&g_fullscreenTransitioning, 1);
            });
        }
        return YES;
    }
}

// NSApplicationDelegate
- (BOOL)applicationShouldTerminateAfterLastWindowClosed:(NSApplication *)sender {
    (void)sender;
    return NO;
}

- (BOOL)applicationShouldHandleReopen:(NSApplication *)sender hasVisibleWindows:(BOOL)flag {
    (void)sender;
    (void)flag;
    [self showMainWindow:nil];
    return YES;
}

- (NSApplicationTerminateReply)applicationShouldTerminate:(NSApplication *)sender {
    (void)sender;
    [self performCleanQuit];
    return NSTerminateCancel;
}

// NSWindowDelegate
- (void)windowDidResize:(NSNotification *)notification {
    (void)notification;
    [self layoutTrafficLights];
}

- (void)windowDidEndLiveResize:(NSNotification *)notification {
    (void)notification;
    [self scheduleLayoutTrafficLights];
}

- (void)windowDidBecomeKey:(NSNotification *)notification {
    (void)notification;
    [self layoutTrafficLights];
    if (self.window) {
        self.window.acceptsMouseMovedEvents = YES;
        if (self.webView) {
            [self.window invalidateCursorRectsForView:self.webView];
        }
    }
    if (!atomic_load(&g_fullscreen) && atomic_load(&g_fullscreenTransitioning) <= 0) {
        linzhuoGoWebEvent((char *)"windowFocus", (char *)"");
    }
}

- (void)windowDidResignKey:(NSNotification *)notification {
    (void)notification;
    if (atomic_load(&g_fullscreenTransitioning) <= 0 && self.window && self.webView) {
        [self.window invalidateCursorRectsForView:self.webView];
        [[NSCursor arrowCursor] set];
    }
}

- (void)windowDidDeminiaturize:(NSNotification *)notification {
    (void)notification;
    [self scheduleLayoutTrafficLights];
}

- (void)windowWillEnterFullScreen:(NSNotification *)notification {
    (void)notification;
    atomic_store(&g_macosSpaceFullscreen, 1);
}

- (void)windowDidEnterFullScreen:(NSNotification *)notification {
    (void)notification;
    atomic_store(&g_macosSpaceFullscreen, 1);
    if (self.window) {
        self.window.acceptsMouseMovedEvents = YES;
        if (self.webView) {
            [self.window invalidateCursorRectsForView:self.webView];
        }
    }
    if (self.webView) {
        [self.webView evaluateJavaScript:@"window.__linzhuoMacSpaceChanged && window.__linzhuoMacSpaceChanged(true)"
                       completionHandler:nil];
    }
}

- (void)windowDidExitFullScreen:(NSNotification *)notification {
    (void)notification;
    atomic_store(&g_macosSpaceFullscreen, 0);
    [self scheduleLayoutTrafficLights];
    if (self.window) {
        self.window.acceptsMouseMovedEvents = YES;
        if (self.webView) {
            [self.window invalidateCursorRectsForView:self.webView];
        }
    }
    [[NSCursor arrowCursor] set];
    if (self.webView) {
        [self.webView evaluateJavaScript:@"window.__linzhuoMacSpaceChanged && window.__linzhuoMacSpaceChanged(false)"
                       completionHandler:nil];
    }
}

- (BOOL)windowShouldClose:(NSWindow *)sender {
    (void)sender;
    if (atomic_load(&g_quitting)) {
        return YES;
    }
    [self hideMainWindow];
    return NO;
}

// WKScriptMessageHandler
- (void)userContentController:(WKUserContentController *)userContentController didReceiveScriptMessage:(WKScriptMessage *)message {
    (void)userContentController;
    if (![message.body isKindOfClass:[NSString class]]) {
        return;
    }
    NSString *jsonStr = (NSString *)message.body;
    // Fast-path native titlebar window drag directly on the main thread while mouseDown event is active.
    if ([jsonStr containsString:@"\"name\":\"lanremoteWindow\""] && [jsonStr containsString:@"\"drag\""]) {
        NSEvent *ev = [NSApp currentEvent];
        if (ev && self.window && (ev.type == NSEventTypeLeftMouseDown || ev.type == NSEventTypeLeftMouseDragged)) {
            [self.window performWindowDragWithEvent:ev];
        }
    }
    const char *utf8 = [jsonStr UTF8String];
    if (utf8) {
        linzhuoGoBridgeMessage((char *)utf8);
    }
}

// WKUIDelegate: auto-grant microphone permission for localhost WebRTC voice input.
- (void)webView:(WKWebView *)webView
requestMediaCapturePermissionForOrigin:(WKSecurityOrigin *)origin
initiatedByFrame:(WKFrameInfo *)frame
           type:(WKMediaCaptureType)type
decisionHandler:(void (^)(WKPermissionDecision decision))decisionHandler API_AVAILABLE(macos(12.0)) {
    (void)webView;
    (void)frame;
    (void)type;
    if ([origin.host isEqualToString:@"127.0.0.1"] || [origin.host isEqualToString:@"localhost"]) {
        decisionHandler(WKPermissionDecisionGrant);
    } else {
        decisionHandler(WKPermissionDecisionDeny);
    }
}

// WKUIDelegate: native file picker for <input type="file"> (sending files to remote).
- (void)webView:(WKWebView *)webView
runOpenPanelWithParameters:(WKOpenPanelParameters *)parameters
initiatedByFrame:(WKFrameInfo *)frame
completionHandler:(void (^)(NSArray<NSURL *> * _Nullable URLs))completionHandler {
    (void)webView;
    (void)frame;
    NSOpenPanel *panel = [NSOpenPanel openPanel];
    panel.canChooseFiles = YES;
    panel.canChooseDirectories = parameters.allowsDirectories;
    panel.allowsMultipleSelection = parameters.allowsMultipleSelection;
    [panel beginSheetModalForWindow:self.window completionHandler:^(NSModalResponse result) {
        if (result == NSModalResponseOK) {
            completionHandler(panel.URLs);
        } else {
            completionHandler(nil);
        }
    }];
}

// WKNavigationDelegate: trigger WKDownload for <a download> and attachment responses.
- (void)webView:(WKWebView *)webView
decidePolicyForNavigationAction:(WKNavigationAction *)navigationAction
decisionHandler:(void (^)(WKNavigationActionPolicy))decisionHandler {
    (void)webView;
    if (@available(macOS 11.3, *)) {
        if (navigationAction.shouldPerformDownload) {
            decisionHandler(WKNavigationActionPolicyDownload);
            return;
        }
    }
    decisionHandler(WKNavigationActionPolicyAllow);
}

- (void)webView:(WKWebView *)webView
decidePolicyForNavigationResponse:(WKNavigationResponse *)navigationResponse
decisionHandler:(void (^)(WKNavigationResponsePolicy))decisionHandler {
    (void)webView;
    if (@available(macOS 11.3, *)) {
        if (!navigationResponse.canShowMIMEType) {
            decisionHandler(WKNavigationResponsePolicyDownload);
            return;
        }
        if ([navigationResponse.response isKindOfClass:[NSHTTPURLResponse class]]) {
            NSHTTPURLResponse *httpResp = (NSHTTPURLResponse *)navigationResponse.response;
            NSString *disp = [httpResp valueForHTTPHeaderField:@"Content-Disposition"];
            if (disp && [[disp lowercaseString] containsString:@"attachment"]) {
                decisionHandler(WKNavigationResponsePolicyDownload);
                return;
            }
        }
    }
    decisionHandler(WKNavigationResponsePolicyAllow);
}

- (void)webView:(WKWebView *)webView navigationAction:(WKNavigationAction *)navigationAction didBecomeDownload:(WKDownload *)download API_AVAILABLE(macos(11.3)) {
    (void)webView;
    (void)navigationAction;
    download.delegate = self;
}

- (void)webView:(WKWebView *)webView navigationResponse:(WKNavigationResponse *)navigationResponse didBecomeDownload:(WKDownload *)download API_AVAILABLE(macos(11.3)) {
    (void)webView;
    (void)navigationResponse;
    download.delegate = self;
}

- (void)webView:(WKWebView *)webView didFinishNavigation:(WKNavigation *)navigation {
    (void)navigation;
    // Restore opaque WebView backing once HTML/CSS has painted so macOS
    // WindowServer can composite fullscreen WebRTC <video> without full-screen
    // alpha blending on every frame.
    @try {
        [webView setValue:@YES forKey:@"drawsBackground"];
    } @catch (NSException *e) {
        (void)e;
    }
    linzhuoGoWebEvent((char *)"didFinishNavigation", (char *)"");
}

- (void)webView:(WKWebView *)webView didFailProvisionalNavigation:(WKNavigation *)navigation withError:(NSError *)error {
    (void)webView;
    (void)navigation;
    const char *msg = error ? [[error localizedDescription] UTF8String] : "unknown";
    linzhuoGoWebEvent((char *)"didFailProvisionalNavigation", (char *)(msg ? msg : "unknown"));
}

- (void)webView:(WKWebView *)webView didFailNavigation:(WKNavigation *)navigation withError:(NSError *)error {
    (void)webView;
    (void)navigation;
    const char *msg = error ? [[error localizedDescription] UTF8String] : "unknown";
    linzhuoGoWebEvent((char *)"didFailNavigation", (char *)(msg ? msg : "unknown"));
}

// WKDownloadDelegate: save received files and exported logs into ~/Downloads/Linzhuo.
- (void)download:(WKDownload *)download
decideDestinationUsingResponse:(NSURLResponse *)response
suggestedFilename:(NSString *)suggestedFilename
completionHandler:(void (^)(NSURL * _Nullable destination))completionHandler API_AVAILABLE(macos(11.3)) {
    (void)response;
    NSString *baseDir = [NSHomeDirectory() stringByAppendingPathComponent:@"Downloads/Linzhuo"];
    NSFileManager *fm = [NSFileManager defaultManager];
    [fm createDirectoryAtPath:baseDir withIntermediateDirectories:YES attributes:nil error:nil];

    NSString *cleanName = [suggestedFilename lastPathComponent];
    if (!cleanName || cleanName.length == 0 || [cleanName isEqualToString:@"."] || [cleanName isEqualToString:@".."]) {
        cleanName = @"download";
    }
    NSString *stem = [cleanName stringByDeletingPathExtension];
    NSString *ext = [cleanName pathExtension];
    NSString *destPath = [baseDir stringByAppendingPathComponent:cleanName];
    int suffix = 1;
    while ([fm fileExistsAtPath:destPath] && suffix < 1000) {
        NSString *candidate = ext.length > 0
            ? [NSString stringWithFormat:@"%@ (%d).%@", stem, suffix, ext]
            : [NSString stringWithFormat:@"%@ (%d)", stem, suffix];
        destPath = [baseDir stringByAppendingPathComponent:candidate];
        suffix++;
    }
    self.downloadPaths[[NSValue valueWithNonretainedObject:download]] = destPath;
    completionHandler([NSURL fileURLWithPath:destPath]);
}

- (void)downloadDidFinish:(WKDownload *)download API_AVAILABLE(macos(11.3)) {
    NSValue *key = [NSValue valueWithNonretainedObject:download];
    NSString *path = self.downloadPaths[key];
    [self.downloadPaths removeObjectForKey:key];
    if (path) {
        [[NSWorkspace sharedWorkspace] activateFileViewerSelectingURLs:@[[NSURL fileURLWithPath:path]]];
    }
}

- (void)download:(WKDownload *)download didFailWithError:(NSError *)error resumeData:(NSData *)resumeData API_AVAILABLE(macos(11.3)) {
    (void)error;
    (void)resumeData;
    [self.downloadPaths removeObjectForKey:[NSValue valueWithNonretainedObject:download]];
}

@end

static NSString* bridgeInitScript(void) {
    return @"(function() {\n"
           @"  window.__linzhuoPlatform = 'darwin';\n"
           @"  if (typeof Object.hasOwn !== 'function') {\n"
           @"    Object.hasOwn = function(o, k) { return o != null && Object.prototype.hasOwnProperty.call(o, k); };\n"
           @"  }\n"
           @"  if (typeof AbortSignal !== 'undefined' && typeof AbortSignal.timeout !== 'function') {\n"
           @"    AbortSignal.timeout = function(ms) {\n"
           @"      var c = new AbortController();\n"
           @"      setTimeout(function() { try { c.abort(new DOMException('Timeout', 'TimeoutError')); } catch(_) { c.abort(); } }, ms);\n"
           @"      return c.signal;\n"
           @"    };\n"
           @"  }\n"
           @"  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID !== 'function') {\n"
           @"    crypto.randomUUID = function() {\n"
           @"      var b = new Uint8Array(16);\n"
           @"      crypto.getRandomValues(b);\n"
           @"      b[6] = (b[6] & 0x0f) | 0x40;\n"
           @"      b[8] = (b[8] & 0x3f) | 0x80;\n"
           @"      var h = Array.from(b, function(x) { return x.toString(16).padStart(2, '0'); }).join('');\n"
           @"      return h.slice(0,8)+'-'+h.slice(8,12)+'-'+h.slice(12,16)+'-'+h.slice(16,20)+'-'+h.slice(20);\n"
           @"    };\n"
           @"  }\n"
           @"  let seq = 1;\n"
           @"  const pending = new Map();\n"
           @"  window.__linzhuoBridgeResolve = function(id, ok, payload) {\n"
           @"    const entry = pending.get(id);\n"
           @"    if (!entry) return;\n"
           @"    pending.delete(id);\n"
           @"    if (ok) {\n"
           @"      try { entry.resolve(JSON.parse(payload)); } catch (_) { entry.resolve(payload); }\n"
           @"    } else {\n"
           @"      entry.reject(new Error(String(payload || '操作失败')));\n"
           @"    }\n"
           @"  };\n"
           @"  function invoke(name, args) {\n"
           @"    return new Promise((resolve, reject) => {\n"
           @"      const id = seq++;\n"
           @"      pending.set(id, { resolve, reject });\n"
           @"      window.webkit.messageHandlers.linzhuo.postMessage(JSON.stringify({ id, name, args }));\n"
           @"    });\n"
           @"  }\n"
           @"  for (const name of [\n"
           @"    'lanremoteWindow',\n"
           @"    'lanremoteFullscreen',\n"
           @"    'lanremoteClipboard',\n"
           @"    'linzhuoAutoStart',\n"
           @"    'lanremoteKeyboardHook',\n"
           @"    'lanremoteSwitchShortcuts',\n"
           @"    'linzhuoUpdate'\n"
           @"  ]) {\n"
           @"    window[name] = (...args) => invoke(name, args);\n"
           @"  }\n"
           @"})();\n";
}

void linzhuoMacRun(const char *launchURL, const uint8_t *iconPNG, size_t iconLen, int startMinimized) {
    @autoreleasepool {
        [NSApplication sharedApplication];
        [NSApp setActivationPolicy:NSApplicationActivationPolicyRegular];

        LinzhuoAppController *ctrl = [[LinzhuoAppController alloc] init];
        g_controller = ctrl;
        [NSApp setDelegate:ctrl];

        NSImage *appIcon = nil;
        if (iconPNG && iconLen > 0) {
            NSData *data = [NSData dataWithBytes:iconPNG length:iconLen];
            appIcon = [[NSImage alloc] initWithData:data];
            if (appIcon) {
                [NSApp setApplicationIconImage:appIcon];
            }
        }
        [ctrl setupMainMenu];
        [ctrl setupStatusBarWithIcon:appIcon];

        NSScreen *scr = [NSScreen mainScreen];
        NSRect vis = scr ? scr.visibleFrame : NSMakeRect(0, 0, 1280, 800);
        CGFloat w = fmin(820.0, fmax(560.0, vis.size.width - 32.0));
        CGFloat h = fmin(580.0, fmax(440.0, vis.size.height - 32.0));
        NSRect frame = NSMakeRect(
            vis.origin.x + (vis.size.width - w) / 2.0,
            vis.origin.y + (vis.size.height - h) / 2.0,
            w, h
        );
        NSWindowStyleMask style = NSWindowStyleMaskTitled | NSWindowStyleMaskClosable |
                                  NSWindowStyleMaskMiniaturizable | NSWindowStyleMaskResizable |
                                  NSWindowStyleMaskFullSizeContentView;
        LinzhuoWindow *win = [[LinzhuoWindow alloc] initWithContentRect:frame
                                                              styleMask:style
                                                                backing:NSBackingStoreBuffered
                                                                  defer:NO];
        win.title = @"邻桌 Linzhuo";
        win.titlebarAppearsTransparent = YES;
        win.titleVisibility = NSWindowTitleHidden;
        if (@available(macOS 10.15, *)) {
            win.backgroundColor = [NSColor colorWithName:nil dynamicProvider:^NSColor * _Nonnull(NSAppearance * _Nonnull appearance) {
                NSAppearanceName best = [appearance bestMatchFromAppearancesWithNames:@[NSAppearanceNameDarkAqua, NSAppearanceNameAqua]];
                if ([best isEqualToString:NSAppearanceNameDarkAqua]) {
                    return [NSColor colorWithSRGBRed:17.0/255.0 green:22.0/255.0 blue:31.0/255.0 alpha:1.0];
                }
                return [NSColor colorWithSRGBRed:245.0/255.0 green:247.0/255.0 blue:251.0/255.0 alpha:1.0];
            }];
        } else {
            win.backgroundColor = [NSColor windowBackgroundColor];
        }
        win.releasedWhenClosed = NO;
        win.acceptsMouseMovedEvents = YES;
        win.minSize = NSMakeSize(560, 440);
        win.delegate = ctrl;

        WKWebViewConfiguration *cfg = [[WKWebViewConfiguration alloc] init];
        cfg.mediaTypesRequiringUserActionForPlayback = WKAudiovisualMediaTypeNone;
        WKUserContentController *ucc = [[WKUserContentController alloc] init];
        [ucc addScriptMessageHandler:ctrl name:@"linzhuo"];
        WKUserScript *script = [[WKUserScript alloc] initWithSource:bridgeInitScript()
                                                      injectionTime:WKUserScriptInjectionTimeAtDocumentStart
                                                   forMainFrameOnly:YES];
        [ucc addUserScript:script];
        cfg.userContentController = ucc;

        WKWebView *wv = [[WKWebView alloc] initWithFrame:win.contentView.bounds configuration:cfg];
        wv.autoresizingMask = NSViewWidthSizable | NSViewHeightSizable;
        @try {
            [wv setValue:@NO forKey:@"drawsBackground"];
        } @catch (NSException *e) {
            (void)e;
        }
        wv.UIDelegate = ctrl;
        wv.navigationDelegate = ctrl;
        [win.contentView addSubview:wv];

        win.webView = wv;
        ctrl.window = win;
        ctrl.webView = wv;
        [ctrl scheduleLayoutTrafficLights];

        // Local monitor catches custom switch shortcuts even if Accessibility isn't granted yet.
        ctrl.localKeyMonitor = [NSEvent addLocalMonitorForEventsMatchingMask:(NSEventMaskKeyDown | NSEventMaskKeyUp)
                                                                     handler:^NSEvent * _Nullable(NSEvent *ev) {
            if (!atomic_load(&g_kbHookActive)) {
                return ev;
            }
            uint16_t kc = ev.keyCode;
            NSEventModifierFlags flags = ev.modifierFlags;
            int ctrlKey = (flags & NSEventModifierFlagControl) != 0;
            int altKey = (flags & NSEventModifierFlagOption) != 0;
            int shiftKey = (flags & NSEventModifierFlagShift) != 0;
            int metaKey = (flags & NSEventModifierFlagCommand) != 0;
            if (kc == 0x64 || kc == 0x67 || ((kc == 0x03 || kc == 0x35) && ctrlKey && metaKey && !altKey && !shiftKey)) {
                return ev;
            }
            uint32_t vk = macKeyCodeToVK(kc);
            const char *dir = matchSwitchShortcut(vk, ctrlKey, altKey, shiftKey, metaKey);
            if (dir) {
                if (ev.type == NSEventTypeKeyDown && !ev.isARepeat) {
                    linzhuoGoSwitchSession((char *)dir);
                }
                return nil;
            }
            return ev;
        }];

        NSString *urlStr = [NSString stringWithUTF8String:launchURL];
        NSURL *url = [NSURL URLWithString:urlStr];
        if (url) {
            [wv loadRequest:[NSURLRequest requestWithURL:url]];
        }

        if (!startMinimized) {
            [win makeKeyAndOrderFront:nil];
            [ctrl scheduleLayoutTrafficLights];
            [NSApp activateIgnoringOtherApps:YES];
        }

        [NSApp run];
    }
}

void linzhuoMacBridgeReply(int64_t id, int ok, const char *payload) {
    NSString *pStr = payload ? [NSString stringWithUTF8String:payload] : @"";
    dispatch_async(dispatch_get_main_queue(), ^{
        if (!g_controller || !g_controller.webView) {
            return;
        }
        NSData *encoded = [NSJSONSerialization dataWithJSONObject:@[pStr ?: @""] options:0 error:nil];
        if (!encoded) {
            return;
        }
        NSString *arr = [[NSString alloc] initWithData:encoded encoding:NSUTF8StringEncoding];
        // arr is ["..."], strip outer [ and ] to get a valid JS string literal.
        NSString *jsLit = [arr substringWithRange:NSMakeRange(1, arr.length - 2)];
        NSString *js = [NSString stringWithFormat:@"window.__linzhuoBridgeResolve && window.__linzhuoBridgeResolve(%lld, %s, %@)",
                        (long long)id, ok ? "true" : "false", jsLit];
        [g_controller.webView evaluateJavaScript:js completionHandler:nil];
    });
}

void linzhuoMacEvalJS(const char *script) {
    if (!script) {
        return;
    }
    NSString *js = [NSString stringWithUTF8String:script];
    dispatch_async(dispatch_get_main_queue(), ^{
        if (g_controller && g_controller.webView && js) {
            [g_controller.webView evaluateJavaScript:js completionHandler:nil];
        }
    });
}

int linzhuoMacWindowAction(const char *action) {
    if (!action) {
        return 0;
    }
    NSString *act = [NSString stringWithUTF8String:action];
    __block int zoomed = 0;
    void (^work)(void) = ^{
        if (!g_controller || !g_controller.window) {
            return;
        }
        NSWindow *win = g_controller.window;
        if ([act isEqualToString:@"minimize"]) {
            [win miniaturize:nil];
        } else if ([act isEqualToString:@"toggleMaximize"]) {
            [win zoom:nil];
        } else if ([act isEqualToString:@"close"]) {
            [g_controller hideMainWindow];
        } else if ([act isEqualToString:@"quit"]) {
            [g_controller performCleanQuit];
        } else if ([act isEqualToString:@"attention"]) {
            [g_controller showMainWindow:nil];
            [NSApp requestUserAttention:NSInformationalRequest];
        }
        zoomed = [win isZoomed] ? 1 : 0;
    };
    if ([NSThread isMainThread]) {
        work();
    } else {
        dispatch_sync(dispatch_get_main_queue(), work);
    }
    return zoomed;
}

int linzhuoMacSetFullscreen(int active) {
    __block int ok = 0;
    void (^work)(void) = ^{
        if (g_controller) {
            ok = [g_controller setNativeFullscreen:(active != 0)] ? 1 : 0;
        }
    };
    if ([NSThread isMainThread]) {
        work();
    } else {
        dispatch_sync(dispatch_get_main_queue(), work);
    }
    return ok;
}

void linzhuoMacRestoreWindow(void) {
    dispatch_async(dispatch_get_main_queue(), ^{
        if (g_controller) {
            [g_controller showMainWindow:nil];
        }
    });
}

void linzhuoMacQuit(void) {
    dispatch_async(dispatch_get_main_queue(), ^{
        if (g_controller) {
            [g_controller performCleanQuit];
        }
    });
}

void linzhuoMacShowError(const char *title, const char *message) {
    NSString *t = title ? [NSString stringWithUTF8String:title] : @"邻桌 Linzhuo";
    NSString *m = message ? [NSString stringWithUTF8String:message] : @"启动失败";
    void (^work)(void) = ^{
        [NSApplication sharedApplication];
        NSAlert *alert = [[NSAlert alloc] init];
        alert.alertStyle = NSAlertStyleCritical;
        alert.messageText = t;
        alert.informativeText = m;
        [alert addButtonWithTitle:@"好"];
        [alert runModal];
    };
    if ([NSThread isMainThread]) {
        work();
    } else {
        dispatch_sync(dispatch_get_main_queue(), work);
    }
}

int linzhuoMacSetKeyboardHook(int active) {
    atomic_store(&g_kbHookActive, active ? 1 : 0);
    if (!active) {
        atomic_store(&g_switchHeldVK, 0);
    }
    __block int hasTap = 0;
    void (^work)(void) = ^{
        if (active) {
            ensureMacEventTap();
        }
        hasTap = (g_eventTap != NULL) ? 1 : 0;
    };
    if ([NSThread isMainThread]) {
        work();
    } else {
        dispatch_sync(dispatch_get_main_queue(), work);
    }
    return hasTap;
}

void linzhuoMacSetSwitchShortcuts(LinzhuoShortcutSpec prev, LinzhuoShortcutSpec next) {
    dispatch_async(dispatch_get_main_queue(), ^{
        if (prev.vk != 0) {
            g_switchPrev = prev;
        }
        if (next.vk != 0) {
            g_switchNext = next;
        }
    });
}

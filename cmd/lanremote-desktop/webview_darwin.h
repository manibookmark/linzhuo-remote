#ifndef LINZHUO_WEBVIEW_DARWIN_H
#define LINZHUO_WEBVIEW_DARWIN_H

#include <stddef.h>
#include <stdint.h>

typedef struct {
    uint32_t vk;
    int ctrl;
    int alt;
    int shift;
    int meta;
} LinzhuoShortcutSpec;

// Initializes NSApplication, main window, WKWebView, menu bar status icon, and enters the run loop.
void linzhuoMacRun(const char *launchURL, const uint8_t *iconPNG, size_t iconLen, int startMinimized);

// Resolves or rejects a JS bridge promise on the main thread.
void linzhuoMacBridgeReply(int64_t id, int ok, const char *payload);

// Evaluates arbitrary JS on the main thread.
void linzhuoMacEvalJS(const char *script);

// Window and app lifecycle controls (safe to call from any thread).
int linzhuoMacWindowAction(const char *action);
int linzhuoMacSetFullscreen(int active);
void linzhuoMacRestoreWindow(void);
void linzhuoMacQuit(void);
void linzhuoMacShowError(const char *title, const char *message);

// Native keyboard hook controls.
int linzhuoMacSetKeyboardHook(int active);
void linzhuoMacSetSwitchShortcuts(LinzhuoShortcutSpec prev, LinzhuoShortcutSpec next);

#endif

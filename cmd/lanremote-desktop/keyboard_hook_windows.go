package main

import (
	"fmt"
	"sync/atomic"
	"unsafe"

	webview "github.com/jchv/go-webview2"
	"golang.org/x/sys/windows"
)

const (
	whKeyboardLL = 13
	wmKeyDown    = 0x0100
	wmKeyUp      = 0x0101
	wmSysKeyDown = 0x0104
	wmSysKeyUp   = 0x0105
	llkhfAltDown = 0x20
	llkhfUp      = 0x80

	vkTab         = 0x09
	vkEscape      = 0x1B
	vkSpace       = 0x20
	vkPrintScreen = 0x2C
	vkLWin        = 0x5B
	vkRWin        = 0x5C
	vkF4          = 0x73
	vkF8          = 0x77
	vkF11         = 0x7A
	vkCtrl        = 0x11
)

var (
	setWindowsHookExW   = user32.NewProc("SetWindowsHookExW")
	unhookWindowsHookEx = user32.NewProc("UnhookWindowsHookEx")
	callNextHookEx      = user32.NewProc("CallNextHookEx")
	getForegroundWindow = user32.NewProc("GetForegroundWindow")
	getAsyncKeyState    = user32.NewProc("GetAsyncKeyState")

	kbHookHandle   uintptr
	kbHookCallback uintptr
	kbHookWindow   webview.WebView
	kbHookHwnd     uintptr
	kbHookActive   atomic.Bool
)

type kbdLLHookStruct struct {
	vkCode      uint32
	scanCode    uint32
	flags       uint32
	time        uint32
	dwExtraInfo uintptr
}

func bindKeyboardHook(window webview.WebView) (func(), error) {
	kbHookWindow = window
	kbHookHwnd = uintptr(window.Window())
	kbHookCallback = windows.NewCallback(lowLevelKeyboardProc)

	hook, _, err := setWindowsHookExW.Call(whKeyboardLL, kbHookCallback, 0, 0)
	if hook == 0 {
		// Non-fatal: still allow normal WebView keyboard input if hook fails.
		_ = err
	} else {
		kbHookHandle = hook
	}

	if err := window.Bind("lanremoteKeyboardHook", func(active bool) bool {
		kbHookActive.Store(active)
		return kbHookHandle != 0
	}); err != nil {
		uninstallKeyboardHook()
		return nil, err
	}
	return uninstallKeyboardHook, nil
}

func uninstallKeyboardHook() {
	kbHookActive.Store(false)
	if kbHookHandle != 0 {
		_, _, _ = unhookWindowsHookEx.Call(kbHookHandle)
		kbHookHandle = 0
	}
}

func lowLevelKeyboardProc(nCode int32, wParam, lParam uintptr) uintptr {
	if nCode >= 0 && kbHookActive.Load() && kbHookHwnd != 0 && kbHookWindow != nil {
		fg, _, _ := getForegroundWindow.Call()
		if fg == kbHookHwnd {
			var info kbdLLHookStruct
			_, _, _ = copyNativeRect.Call(uintptr(unsafe.Pointer(&info)), lParam, unsafe.Sizeof(info))
			code, intercept := mapInterceptedKey(info.vkCode, info.flags, wParam)
			if intercept {
				down := (wParam == wmKeyDown || wParam == wmSysKeyDown) && (info.flags&llkhfUp == 0)
				win := kbHookWindow
				win.Dispatch(func() {
					win.Eval(fmt.Sprintf("window.__linzhuoNativeKey && window.__linzhuoNativeKey(%q, %t)", code, down))
				})
				return 1
			}
		}
	}
	ret, _, _ := callNextHookEx.Call(kbHookHandle, uintptr(nCode), wParam, lParam)
	return ret
}

func mapInterceptedKey(vk, flags uint32, wParam uintptr) (string, bool) {
	// Never intercept local escape hatches.
	if vk == vkF8 || vk == vkF11 {
		return "", false
	}
	altDown := (flags & llkhfAltDown) != 0
	ctrlState, _, _ := getAsyncKeyState.Call(uintptr(vkCtrl))
	ctrlDown := (ctrlState & 0x8000) != 0

	switch vk {
	case vkLWin:
		return "MetaLeft", true
	case vkRWin:
		return "MetaRight", true
	case vkPrintScreen:
		return "PrintScreen", true
	case vkTab:
		if altDown {
			return "Tab", true
		}
	case vkEscape:
		if altDown || ctrlDown {
			return "Escape", true
		}
	case vkF4:
		if altDown {
			return "F4", true
		}
	case vkSpace:
		if altDown {
			return "Space", true
		}
	}
	return "", false
}

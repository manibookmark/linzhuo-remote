package main

import (
	"fmt"
	"os"
	"os/exec"
	"unsafe"

	webview "github.com/jchv/go-webview2"
	"golang.org/x/sys/windows"
)

const (
	wmClose         = 0x0010
	wmNCDestroy     = 0x0082
	wmNCCalcSize    = 0x0083
	wmNCHitTest     = 0x0084
	wmNCLButtonDown = 0x00a1
	htCaption       = 2
	htLeft          = 10
	htRight         = 11
	htTop           = 12
	htTopLeft       = 13
	htTopRight      = 14
	htBottom        = 15
	htBottomLeft    = 16
	htBottomRight   = 17
	frameSubclass   = 1
	swpNoSize       = 0x0001
	swpNoMove       = 0x0002
	swpNoZOrder     = 0x0004
	swpNoActivate   = 0x0010
	swpFrameChanged = 0x0020
	swpNoOwnerOrder = 0x0200
)

var (
	comctl32             = windows.NewLazySystemDLL("comctl32.dll")
	setWindowSubclass    = comctl32.NewProc("SetWindowSubclass")
	removeWindowSubclass = comctl32.NewProc("RemoveWindowSubclass")
	defSubclassProc      = comctl32.NewProc("DefSubclassProc")
	frameCallback        uintptr
	copyNativeRect       = windows.NewLazySystemDLL("ntdll.dll").NewProc("RtlMoveMemory")

	isZoomedWindow    = user32.NewProc("IsZoomed")
	setWindowPos      = user32.NewProc("SetWindowPos")
	getWindowRect     = user32.NewProc("GetWindowRect")
	monitorFromWindow = user32.NewProc("MonitorFromWindow")
	getMonitorInfo    = user32.NewProc("GetMonitorInfoW")
	getDPIForWindow   = user32.NewProc("GetDpiForWindow")
	showNativeWindow  = user32.NewProc("ShowWindow")
	postWindowMessage = user32.NewProc("PostMessageW")
	getCursorPos      = user32.NewProc("GetCursorPos")
	releaseCapture    = user32.NewProc("ReleaseCapture")
	flashWindow       = user32.NewProc("FlashWindowEx")
	monitorFullscreen bool
)

type windowRect struct{ left, top, right, bottom int32 }

type monitorInfo struct {
	size    uint32
	monitor windowRect
	work    windowRect
	flags   uint32
}

type flashInfo struct {
	size    uint32
	window  uintptr
	flags   uint32
	count   uint32
	timeout uint32
}

func windowSizes() (width, height uint, minWidth, minHeight int) {
	dpi := uintptr(96)
	getDPI := user32.NewProc("GetDpiForSystem")
	if getDPI.Find() == nil {
		if value, _, _ := getDPI.Call(); value != 0 {
			dpi = value
		}
	}
	width, height = uint(780*dpi/96), uint(560*dpi/96)
	var work windowRect
	const getWorkArea = 0x0030
	if ok, _, _ := user32.NewProc("SystemParametersInfoW").Call(getWorkArea, 0, uintptr(unsafe.Pointer(&work)), 0); ok != 0 {
		width = min(width, uint(max(1, work.right-work.left-32)))
		height = min(height, uint(max(1, work.bottom-work.top-32)))
	}
	return width, height, int(min(width, uint(540*dpi/96))), int(min(height, uint(420*dpi/96)))
}

func installWindowFrame(window webview.WebView) error {
	hwnd := uintptr(window.Window())
	frameCallback = windows.NewCallback(frameProc)
	result, _, err := setWindowSubclass.Call(hwnd, frameCallback, frameSubclass, 0)
	if result == 0 {
		return fmt.Errorf("无法初始化应用窗口边框：%w", err)
	}
	if success, _, err := setWindowPos.Call(hwnd, 0, 0, 0, 0, 0, swpFrameChanged|swpNoSize|swpNoMove|swpNoZOrder|swpNoActivate); success == 0 {
		return fmt.Errorf("无法调整应用窗口：%w", err)
	}
	setBorderColor := windows.NewLazySystemDLL("dwmapi.dll").NewProc("DwmSetWindowAttribute")
	if setBorderColor.Find() == nil {
		const borderColor = 34
		colorNone := uint32(0xfffffffe)
		_, _, _ = setBorderColor.Call(hwnd, borderColor, uintptr(unsafe.Pointer(&colorNone)), unsafe.Sizeof(colorNone))
	}
	installTrayIcon(hwnd)
	return window.Bind("lanremoteWindow", func(action string) bool {
		switch action {
		case "minimize":
			const minimize = 6
			_, _, _ = showNativeWindow.Call(hwnd, minimize)
		case "toggleMaximize":
			const maximize, restore = 3, 9
			if maximized(hwnd) {
				_, _, _ = showNativeWindow.Call(hwnd, restore)
			} else {
				_, _, _ = showNativeWindow.Call(hwnd, maximize)
			}
		case "close":
			hideToTray(hwnd)
		case "quit":
			quitApp(hwnd)
		case "open-logs":
			if cache, err := os.UserCacheDir(); err == nil {
				logPath := desktopLogPath(cache)
				_ = exec.Command("explorer.exe", "/select,"+logPath).Start()
			}
		case "open-vbcable":
			_ = exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", "https://vb-audio.com/Cable/").Start()
		case "drag":
			var point struct{ x, y int32 }
			if success, _, _ := getCursorPos.Call(uintptr(unsafe.Pointer(&point))); success != 0 {
				_, _, _ = releaseCapture.Call()
				position := uintptr(uint16(point.x)) | uintptr(uint16(point.y))<<16
				_, _, _ = postWindowMessage.Call(hwnd, wmNCLButtonDown, htCaption, position)
			}
		case "attention":
			restoreFromTray(hwnd)
			const flashTaskbar = 2
			info := flashInfo{window: hwnd, flags: flashTaskbar, count: 3}
			info.size = uint32(unsafe.Sizeof(info))
			_, _, _ = flashWindow.Call(uintptr(unsafe.Pointer(&info)))
		}
		return maximized(hwnd)
	})
}

func frameProc(hwnd, message, wParam, lParam, _, _ uintptr) uintptr {
	switch message {
	case wmNCCalcSize:
		// Let the WebView fill the original window. A maximized window's outer
		// rectangle includes an invisible resize margin, so use the work area.
		if wParam != 0 && lParam != 0 && !monitorFullscreen && maximized(hwnd) {
			const nearestMonitor = 2
			monitor, _, _ := monitorFromWindow.Call(hwnd, nearestMonitor)
			info := monitorInfo{}
			info.size = uint32(unsafe.Sizeof(info))
			if success, _, _ := getMonitorInfo.Call(monitor, uintptr(unsafe.Pointer(&info))); success != 0 {
				var next windowRect
				_, _, _ = copyNativeRect.Call(uintptr(unsafe.Pointer(&next)), lParam, unsafe.Sizeof(next))
				// Windows can report the old maximized state during restoration.
				if next.right-next.left >= info.work.right-info.work.left && next.bottom-next.top >= info.work.bottom-info.work.top {
					_, _, _ = copyNativeRect.Call(lParam, uintptr(unsafe.Pointer(&info.work)), unsafe.Sizeof(info.work))
				}
			}
		}
		return 0
	case wmNCHitTest:
		if !monitorFullscreen && !maximized(hwnd) {
			if hit := resizeHit(hwnd, lParam); hit != 0 {
				return hit
			}
		}
	case wmTrayIcon:
		handleTrayMessage(hwnd, lParam)
		return 0
	case wmDestroy:
		removeTrayIcon(hwnd)
	case wmNCDestroy:
		removeTrayIcon(hwnd)
		_, _, _ = removeWindowSubclass.Call(hwnd, frameCallback, frameSubclass)
	}
	result, _, _ := defSubclassProc.Call(hwnd, message, wParam, lParam)
	return result
}

func maximized(hwnd uintptr) bool {
	result, _, _ := isZoomedWindow.Call(hwnd)
	return result != 0
}

func resizeHit(hwnd, packedPoint uintptr) uintptr {
	var rect windowRect
	if success, _, _ := getWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&rect))); success == 0 {
		return 0
	}
	x, y := int32(int16(packedPoint)), int32(int16(packedPoint>>16))
	margin := int32(6)
	if getDPIForWindow.Find() == nil {
		if dpi, _, _ := getDPIForWindow.Call(hwnd); dpi != 0 {
			margin = int32((6*dpi + 48) / 96)
		}
	}
	left, right := x < rect.left+margin, x >= rect.right-margin
	top, bottom := y < rect.top+margin, y >= rect.bottom-margin
	switch {
	case top && left:
		return htTopLeft
	case top && right:
		return htTopRight
	case bottom && left:
		return htBottomLeft
	case bottom && right:
		return htBottomRight
	case left:
		return htLeft
	case right:
		return htRight
	case top:
		return htTop
	case bottom:
		return htBottom
	}
	return 0
}

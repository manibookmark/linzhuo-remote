package main

import (
	"sync/atomic"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	wmDestroy       = 0x0002
	wmNull          = 0x0000
	wmApp           = 0x8000
	wmTrayIcon      = wmApp + 1
	wmLButtonUp     = 0x0202
	wmLButtonDblClk = 0x0203
	wmRButtonUp     = 0x0205
	wmContextMenu   = 0x007B

	nimAdd    = 0x00000000
	nimDelete = 0x00000002
	nifMsg    = 0x00000001
	nifIcon   = 0x00000002
	nifTip    = 0x00000004

	imageIcon     = 1
	lrDefaultSize = 0x00000040
	lrShared      = 0x00008000

	swHide    = 0
	swShow    = 5
	swRestore = 9

	mfString      = 0x00000000
	mfSeparator   = 0x00000800
	tpmReturnCmd  = 0x0100
	tpmRightBtn   = 0x0002
	tpmBottomAlgn = 0x0020

	trayMenuShow = 1001
	trayMenuQuit = 1002
)

var (
	shell32         = windows.NewLazySystemDLL("shell32.dll")
	shellNotifyIcon = shell32.NewProc("Shell_NotifyIconW")
	kernel32        = windows.NewLazySystemDLL("kernel32.dll")
	getModuleHandle = kernel32.NewProc("GetModuleHandleW")

	loadImageW          = user32.NewProc("LoadImageW")
	createPopupMenu     = user32.NewProc("CreatePopupMenu")
	appendMenuW         = user32.NewProc("AppendMenuW")
	setMenuDefaultItem  = user32.NewProc("SetMenuDefaultItem")
	trackPopupMenu      = user32.NewProc("TrackPopupMenu")
	destroyMenu         = user32.NewProc("DestroyMenu")
	setForegroundWindow = user32.NewProc("SetForegroundWindow")
	isWindowVisible     = user32.NewProc("IsWindowVisible")
	isIconic            = user32.NewProc("IsIconic")

	trayInstalled atomic.Bool
)

type notifyIconData struct {
	cbSize           uint32
	hWnd             uintptr
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            uintptr
	szTip            [128]uint16
	dwState          uint32
	dwStateMask      uint32
	szInfo           [256]uint16
	uVersion         uint32
	szInfoTitle      [64]uint16
	dwInfoFlags      uint32
	guidItem         windows.GUID
	hBalloonIcon     uintptr
}

func installTrayIcon(hwnd uintptr) {
	if trayInstalled.Load() {
		return
	}
	hInstance, _, _ := getModuleHandle.Call(0)
	// Icon resource ID 1 is embedded by go-winres in build-windows.ps1.
	hIcon, _, _ := loadImageW.Call(hInstance, 1, imageIcon, 0, 0, lrDefaultSize|lrShared)
	if hIcon == 0 {
		// Fallback to standard application icon when running via `go run` without rsrc.
		const idiApplication = 32512
		hIcon, _, _ = loadImageW.Call(0, idiApplication, imageIcon, 0, 0, lrDefaultSize|lrShared)
	}
	var data notifyIconData
	data.cbSize = uint32(unsafe.Sizeof(data))
	data.hWnd = hwnd
	data.uID = 1
	data.uFlags = nifMsg | nifIcon | nifTip
	data.uCallbackMessage = wmTrayIcon
	data.hIcon = hIcon
	tip, _ := windows.UTF16FromString(appTitle)
	copy(data.szTip[:], tip)
	if ok, _, _ := shellNotifyIcon.Call(nimAdd, uintptr(unsafe.Pointer(&data))); ok != 0 {
		trayInstalled.Store(true)
	}
}

func removeTrayIcon(hwnd uintptr) {
	if !trayInstalled.Swap(false) {
		return
	}
	var data notifyIconData
	data.cbSize = uint32(unsafe.Sizeof(data))
	data.hWnd = hwnd
	data.uID = 1
	_, _, _ = shellNotifyIcon.Call(nimDelete, uintptr(unsafe.Pointer(&data)))
}

func hideToTray(hwnd uintptr) {
	if trayInstalled.Load() {
		_, _, _ = showNativeWindow.Call(hwnd, swHide)
		return
	}
	// If tray icon failed to register, fall back to closing normally.
	_, _, _ = postWindowMessage.Call(hwnd, wmClose, 0, 0)
}

func restoreFromTray(hwnd uintptr) {
	visible, _, _ := isWindowVisible.Call(hwnd)
	minimized, _, _ := isIconic.Call(hwnd)
	if minimized != 0 {
		_, _, _ = showNativeWindow.Call(hwnd, swRestore)
	} else if visible == 0 {
		_, _, _ = showNativeWindow.Call(hwnd, swShow)
	}
	_, _, _ = setForegroundWindow.Call(hwnd)
	notifyWindowRestored(hwnd)
}

func handleTrayMessage(hwnd, lParam uintptr) {
	event := uint32(lParam & 0xffff)
	switch event {
	case wmLButtonUp, wmLButtonDblClk:
		restoreFromTray(hwnd)
	case wmRButtonUp, wmContextMenu:
		showTrayMenu(hwnd)
	}
}

func showTrayMenu(hwnd uintptr) {
	menu, _, _ := createPopupMenu.Call()
	if menu == 0 {
		return
	}
	defer destroyMenu.Call(menu)

	openLabel, _ := windows.UTF16PtrFromString("打开邻桌")
	quitLabel, _ := windows.UTF16PtrFromString("退出邻桌")
	_, _, _ = appendMenuW.Call(menu, mfString, trayMenuShow, uintptr(unsafe.Pointer(openLabel)))
	_, _, _ = appendMenuW.Call(menu, mfSeparator, 0, 0)
	_, _, _ = appendMenuW.Call(menu, mfString, trayMenuQuit, uintptr(unsafe.Pointer(quitLabel)))
	_, _, _ = setMenuDefaultItem.Call(menu, trayMenuShow, 0)

	var pt struct{ x, y int32 }
	_, _, _ = getCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	_, _, _ = setForegroundWindow.Call(hwnd)
	cmd, _, _ := trackPopupMenu.Call(
		menu,
		tpmReturnCmd|tpmRightBtn|tpmBottomAlgn,
		uintptr(pt.x),
		uintptr(pt.y),
		0,
		hwnd,
		0,
	)
	_, _, _ = postWindowMessage.Call(hwnd, wmNull, 0, 0)

	switch cmd {
	case trayMenuShow:
		restoreFromTray(hwnd)
	case trayMenuQuit:
		quitApp(hwnd)
	}
}

func quitApp(hwnd uintptr) {
	removeTrayIcon(hwnd)
	_, _, _ = postWindowMessage.Call(hwnd, wmClose, 0, 0)
}

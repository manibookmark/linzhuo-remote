package main

import (
	"errors"
	"fmt"
	"unsafe"

	webview "github.com/jchv/go-webview2"
)

const (
	windowStyleIndex      = ^uintptr(15) // GWL_STYLE (-16)
	styleOverlappedWindow = 0x00cf0000
	styleMaximized        = 0x01000000
	stylePopup            = 0x80000000
)

var (
	getWindowStyle     = user32.NewProc("GetWindowLongW")
	setWindowStyle     = user32.NewProc("SetWindowLongW")
	getWindowPlacement = user32.NewProc("GetWindowPlacement")
	setWindowPlacement = user32.NewProc("SetWindowPlacement")
)

type windowPlacement struct {
	size, flags, show                  uint32
	minimizedX, minimizedY, maxX, maxY int32
	normal                             windowRect
}

type fullscreenPlacement struct {
	style     uintptr
	placement windowPlacement
}

func bindFullscreen(window webview.WebView) error {
	var saved fullscreenPlacement
	return window.Bind("lanremoteFullscreen", func(active bool) (bool, error) {
		if active == monitorFullscreen {
			return true, nil
		}
		hwnd := uintptr(window.Window())
		if !active {
			err := saved.restore(hwnd)
			return err == nil, err
		}
		err := saved.enter(hwnd)
		return err == nil, err
	})
}

func (s *fullscreenPlacement) enter(hwnd uintptr) error {
	s.placement.size = uint32(unsafe.Sizeof(s.placement))
	if ok, _, err := getWindowPlacement.Call(hwnd, uintptr(unsafe.Pointer(&s.placement))); ok == 0 {
		return fmt.Errorf("无法取得窗口位置：%w", err)
	}
	style, _, err := getWindowStyle.Call(hwnd, windowStyleIndex)
	if style == 0 {
		return fmt.Errorf("无法取得窗口样式：%w", err)
	}
	s.style = style
	const nearestMonitor = 2
	monitor, _, _ := monitorFromWindow.Call(hwnd, nearestMonitor)
	info := monitorInfo{size: uint32(unsafe.Sizeof(monitorInfo{}))}
	if ok, _, err := getMonitorInfo.Call(monitor, uintptr(unsafe.Pointer(&info))); ok == 0 {
		return fmt.Errorf("无法取得当前显示器：%w", err)
	}
	monitorFullscreen = true
	fullscreenStyle := style&^(styleOverlappedWindow|styleMaximized) | stylePopup
	if old, _, err := setWindowStyle.Call(hwnd, windowStyleIndex, fullscreenStyle); old == 0 {
		monitorFullscreen = false
		return fmt.Errorf("无法切换到全屏窗口：%w", err)
	}
	rect := info.monitor
	if ok, _, err := setWindowPos.Call(hwnd, 0, uintptr(rect.left), uintptr(rect.top),
		uintptr(rect.right-rect.left), uintptr(rect.bottom-rect.top), swpFrameChanged|swpNoOwnerOrder); ok == 0 {
		return errors.Join(fmt.Errorf("无法铺满当前显示器：%w", err), s.restore(hwnd))
	}
	return nil
}

func (s *fullscreenPlacement) restore(hwnd uintptr) error {
	if old, _, err := setWindowStyle.Call(hwnd, windowStyleIndex, s.style); old == 0 {
		return fmt.Errorf("无法恢复窗口样式：%w", err)
	}
	monitorFullscreen = false
	if ok, _, err := setWindowPlacement.Call(hwnd, uintptr(unsafe.Pointer(&s.placement))); ok == 0 {
		return fmt.Errorf("无法恢复窗口位置：%w", err)
	}
	const flags = swpFrameChanged | swpNoSize | swpNoMove | swpNoZOrder | swpNoActivate
	if ok, _, err := setWindowPos.Call(hwnd, 0, 0, 0, 0, 0, flags); ok == 0 {
		return fmt.Errorf("无法刷新恢复后的窗口：%w", err)
	}
	return nil
}

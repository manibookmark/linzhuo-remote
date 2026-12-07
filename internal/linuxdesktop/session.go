// Package linuxdesktop identifies the local desktop used by Linux capture and input.
package linuxdesktop

import (
	"errors"
	"os"
	"regexp"
	"strings"
)

var localDisplay = regexp.MustCompile(`^:[0-9]+(\.[0-9]+)?$`)

func IsWayland() bool {
	return strings.EqualFold(os.Getenv("XDG_SESSION_TYPE"), "wayland") || os.Getenv("WAYLAND_DISPLAY") != ""
}

// X11Display returns the local X display in the same form for XGB and FFmpeg.
// A Wayland desktop may also export DISPLAY for its XWayland applications.
func X11Display() (string, error) {
	if IsWayland() {
		return "", errors.New("当前是 Wayland 桌面，请通过系统远程桌面授权窗口共享屏幕")
	}
	display := os.Getenv("DISPLAY")
	if display == "" {
		return "", errors.New("未检测到 DISPLAY，请在已登录的本机 X11 图形桌面中启动邻桌")
	}
	display = strings.TrimPrefix(strings.TrimPrefix(display, "unix/"), "unix")
	if !localDisplay.MatchString(display) {
		return "", errors.New("Linux 被控端需要本地 X11 显示，请从本机桌面启动邻桌")
	}
	return display, nil
}

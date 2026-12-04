package main

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	webview "github.com/jchv/go-webview2"
	"golang.org/x/sys/windows/registry"
)

const (
	autoStartRegPath = `Software\Microsoft\Windows\CurrentVersion\Run`
	autoStartRegName = "Linzhuo"
	minimizedArg     = "--minimized"
)

func hasMinimizedArg(args []string) bool {
	for _, arg := range args {
		if arg == minimizedArg {
			return true
		}
	}
	return false
}

func autoStartCommand() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return fmt.Sprintf(`"%s" %s`, exe, minimizedArg), nil
}

func isAutoStartEnabled() bool {
	key, err := registry.OpenKey(registry.CURRENT_USER, autoStartRegPath, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer key.Close()
	val, _, err := key.GetStringValue(autoStartRegName)
	return err == nil && strings.TrimSpace(val) != ""
}

func setAutoStart(enabled bool) error {
	key, _, err := registry.CreateKey(registry.CURRENT_USER, autoStartRegPath, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("无法访问开机自启注册表项：%w", err)
	}
	defer key.Close()
	if !enabled {
		if err := key.DeleteValue(autoStartRegName); err != nil && !errors.Is(err, registry.ErrNotExist) {
			return fmt.Errorf("无法取消开机自启：%w", err)
		}
		return nil
	}
	cmd, err := autoStartCommand()
	if err != nil {
		return fmt.Errorf("无法定位邻桌程序路径：%w", err)
	}
	if err := key.SetStringValue(autoStartRegName, cmd); err != nil {
		return fmt.Errorf("无法设置开机自启：%w", err)
	}
	return nil
}

func bindAutoStart(window webview.WebView, launchURL string) error {
	_, capKey, ok := strings.Cut(launchURL, "#desktop=")
	if !ok || capKey == "" {
		return errors.New("无法初始化开机自启设置")
	}
	return window.Bind("linzhuoAutoStart", func(action, capability string) (bool, error) {
		if subtle.ConstantTimeCompare([]byte(capKey), []byte(capability)) != 1 {
			return false, errors.New("请在当前邻桌窗口修改设置")
		}
		switch action {
		case "status":
			return isAutoStartEnabled(), nil
		case "enable":
			if err := setAutoStart(true); err != nil {
				return isAutoStartEnabled(), err
			}
			return true, nil
		case "disable":
			if err := setAutoStart(false); err != nil {
				return isAutoStartEnabled(), err
			}
			return false, nil
		default:
			return false, errors.New("无效的自启操作")
		}
	})
}

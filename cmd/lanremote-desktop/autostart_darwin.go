//go:build darwin

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	macLaunchAgentLabel = "cn.zj-ai.linzhuo"
	minimizedArg        = "--minimized"
)

func hasMinimizedArg(args []string) bool {
	for _, arg := range args {
		if arg == minimizedArg {
			return true
		}
	}
	return false
}

func macLaunchAgentPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", errors.New("无法定位用户主目录")
	}
	return filepath.Join(home, "Library", "LaunchAgents", macLaunchAgentLabel+".plist"), nil
}

func isAutoStartEnabled() bool {
	p, err := macLaunchAgentPath()
	if err != nil {
		return false
	}
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

func xmlEscape(s string) string {
	r := strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
		`"`, "&quot;",
		"'", "&apos;",
	)
	return r.Replace(s)
}

func setAutoStart(enabled bool) error {
	plistPath, err := macLaunchAgentPath()
	if err != nil {
		return err
	}
	if !enabled {
		if err := os.Remove(plistPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("无法取消开机自启：%w", err)
		}
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("无法定位邻桌程序路径：%w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	if err := os.MkdirAll(filepath.Dir(plistPath), 0o755); err != nil {
		return fmt.Errorf("无法创建 LaunchAgents 目录：%w", err)
	}
	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>%s</string>
	<key>ProgramArguments</key>
	<array>
		<string>%s</string>
		<string>%s</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<false/>
</dict>
</plist>
`, macLaunchAgentLabel, xmlEscape(exe), minimizedArg)
	if err := os.WriteFile(plistPath, []byte(plist), 0o644); err != nil {
		return fmt.Errorf("无法写入开机自启配置：%w", err)
	}
	return nil
}

package capture

import (
	"fmt"
	"strings"
)

// DesktopDiag summarizes the local display, GPU adapter, and desktop session
// state relevant to diagnosing screen capture failures.
type DesktopDiag struct {
	DesktopName      string
	DesktopError     string
	Locked           bool
	RemoteSession    bool
	SessionID        uint32
	ConsoleSessionID uint32
	HasSessionIDs    bool
	Monitors         int
	Width            int
	Height           int
	Adapters         []string
}

// DisconnectedSession reports whether the current process is running in a
// non-console Windows session (for example, a disconnected RDP session or
// fast-user-switched background desktop).
func (d DesktopDiag) DisconnectedSession() bool {
	return d.HasSessionIDs && d.ConsoleSessionID != 0xFFFFFFFF && d.SessionID != d.ConsoleSessionID
}

// Format returns a compact, single-line diagnostic summary suitable for logs
// and NodeReport metadata.
func (d DesktopDiag) Format() string {
	var parts []string
	if d.Width > 0 && d.Height > 0 {
		parts = append(parts, fmt.Sprintf("%dx%d", d.Width, d.Height))
	}
	if d.Monitors > 0 {
		parts = append(parts, fmt.Sprintf("monitors=%d", d.Monitors))
	} else if d.HasSessionIDs {
		parts = append(parts, "monitors=0")
	}
	if d.DesktopName != "" {
		parts = append(parts, "desktop="+d.DesktopName)
	} else if d.DesktopError != "" {
		parts = append(parts, "desktopErr="+d.DesktopError)
	}
	if d.Locked {
		parts = append(parts, "locked=true")
	}
	if d.RemoteSession {
		parts = append(parts, "rdp=true")
	}
	if d.HasSessionIDs {
		parts = append(parts, fmt.Sprintf("session=%d/console=%d", d.SessionID, d.ConsoleSessionID))
	}
	if len(d.Adapters) > 0 {
		parts = append(parts, "adapters=["+strings.Join(d.Adapters, ", ")+"]")
	}
	return strings.Join(parts, " ")
}

func isAccessDeniedError(err error) bool {
	if err == nil {
		return false
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "access denied") ||
		strings.Contains(low, "error 5") ||
		strings.Contains(low, "e_accessdenied")
}

// DescribeCaptureFailure inspects the capture error alongside current local
// desktop/session diagnostics and returns a clear, actionable Chinese message.
func DescribeCaptureFailure(err error) string {
	return describeCaptureFailure(DesktopDiagnostics(), err)
}

func describeCaptureFailure(diag DesktopDiag, err error) string {
	accessDenied := isAccessDeniedError(err)
	if diag.DisconnectedSession() {
		if diag.RemoteSession {
			return fmt.Sprintf("无法采集画面：被控电脑当前运行在已断开或后台的 Windows 远程桌面（RDP）会话中（会话 %d ≠ 控制台 %d）。请在被控电脑本机解锁登录，或重新打开该远程桌面窗口后重试。", diag.SessionID, diag.ConsoleSessionID)
		}
		return fmt.Sprintf("无法采集画面：被控电脑当前不在前台登录桌面中（会话 %d ≠ 控制台 %d，常见于切换用户或远程桌面断开后）。请在被控电脑本机解锁桌面后重试。", diag.SessionID, diag.ConsoleSessionID)
	}
	if diag.Locked {
		if strings.EqualFold(diag.DesktopName, "Screen-saver") {
			return "无法采集画面：被控电脑当前处于屏保状态。请在被控电脑移动鼠标或解锁后重试。"
		}
		return "无法采集画面：被控电脑当前处于锁屏或系统权限弹窗（UAC）界面，Windows 安全机制禁止程序采集该画面。请先在被控电脑解锁屏幕或关闭 UAC 弹窗后再连接。"
	}
	if diag.RemoteSession && accessDenied {
		return "无法采集画面：被控电脑当前运行在 Windows 远程桌面（RDP）会话中且采集被系统拒绝。请保持该远程桌面窗口处于前台打开状态，或改为在被控电脑本机桌面运行邻桌。"
	}
	if diag.HasSessionIDs && diag.Monitors == 0 {
		return "无法采集画面：被控电脑当前未检测到可用显示器（可能已熄屏、合盖或未连接显示器/显卡欺骗器）。请点亮屏幕或接入显示器后重试。"
	}
	if accessDenied {
		return "无法采集画面：Windows 拒绝了屏幕采集访问（DXGI Access Denied / Error 5）。常见原因：被控电脑处于锁屏或 UAC 弹窗、显示器已熄屏/防窥黑屏、或安全软件拦截了桌面捕获。请先在被控电脑解锁亮屏后重试。"
	}
	return "无法采集画面：请确认被控电脑已解锁并保持亮屏，可在设置「全网诊断日志」查看详细采集报错。"
}

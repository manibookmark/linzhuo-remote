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
	WinStation       string
	ConnectState     string
	Disconnected     bool
	Locked           bool
	RemoteSession    bool
	SessionID        uint32
	ConsoleSessionID uint32
	HasSessionIDs    bool
	Monitors         int
	Width            int
	Height           int
	Adapters         []string
	DXGI             string
	WTSSessions      []string
}

// DisconnectedSession reports whether the current process is running in a
// disconnected or non-console Windows session (for example, after closing a
// Windows RDP window or fast-user-switching away).
func (d DesktopDiag) DisconnectedSession() bool {
	return d.Disconnected || (d.HasSessionIDs && d.ConsoleSessionID != 0xFFFFFFFF && d.SessionID != d.ConsoleSessionID)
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
	if d.WinStation != "" {
		parts = append(parts, "station="+d.WinStation)
	}
	if d.ConnectState != "" {
		parts = append(parts, "state="+d.ConnectState)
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
	if d.DXGI != "" {
		parts = append(parts, "dxgi="+d.DXGI)
	}
	if len(d.WTSSessions) > 0 {
		parts = append(parts, "wts=["+strings.Join(d.WTSSessions, ", ")+"]")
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

func isNoDXGIOutputError(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(strings.ToLower(err.Error()), "failed to enumerate dxgi output")
}

func isNoRTPTimeoutError(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(strings.ToLower(err.Error()), "no rtp packets within")
}

func isDarwinScreenPermissionDeniedError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	low := strings.ToLower(msg)
	return strings.Contains(low, "declined tcc") ||
		strings.Contains(msg, "屏幕录制权限")
}

// DescribeCaptureFailure inspects the capture error alongside current local
// desktop/session diagnostics and returns a clear, actionable Chinese message.
func DescribeCaptureFailure(err error) string {
	return describeCaptureFailure(DesktopDiagnostics(), err)
}

func describeCaptureFailure(diag DesktopDiag, err error) string {
	if isDarwinScreenPermissionDeniedError(err) {
		return "无法采集画面：macOS 尚未授予邻桌「屏幕录制」权限。请在被控 Mac 的「系统设置/偏好设置 → 隐私与安全性 → 屏幕录制」中勾选「邻桌 Linzhuo」，并重启邻桌后重试。"
	}
	accessDenied := isAccessDeniedError(err)
	noDXGI := isNoDXGIOutputError(err)
	if diag.Disconnected {
		return fmt.Sprintf("无法采集画面：被控电脑当前处于「已断开的远程桌面（RDP）会话」状态（会话 %d，无显示输出）。直接点叉关闭 Windows 远程桌面会让系统锁屏并卸载虚拟显示器。请直接到被控电脑本机解锁登录；若只能通过 RDP 操作，请在 RDP 内用管理员权限运行 tscon %d /dest:console 切回本机桌面再断开。", diag.SessionID, diag.SessionID)
	}
	if diag.DisconnectedSession() {
		if diag.RemoteSession {
			return fmt.Sprintf("无法采集画面：被控电脑当前运行在已断开或后台的 Windows 远程桌面（RDP）会话中（会话 %d ≠ 控制台 %d）。请在被控电脑本机解锁登录，或运行 tscon %d /dest:console 切回本机桌面后重试。", diag.SessionID, diag.ConsoleSessionID, diag.SessionID)
		}
		return fmt.Sprintf("无法采集画面：被控电脑当前不在前台登录桌面中（会话 %d ≠ 控制台 %d，常见于切换用户或远程桌面断开后）。请在被控电脑本机解锁桌面后重试。", diag.SessionID, diag.ConsoleSessionID)
	}
	if diag.Locked {
		if strings.EqualFold(diag.DesktopName, "Screen-saver") {
			return "无法采集画面：被控电脑当前处于屏保状态。请在被控电脑移动鼠标或解锁后重试。"
		}
		return "无法采集当前画面：Windows 可能已锁屏或正在显示系统权限弹窗（UAC）。请在被控电脑的邻桌设置「Windows 锁屏与无人值守」中开启服务；若服务已开启，请检查被控服务是否就绪后重新连接。"
	}
	if diag.RemoteSession || strings.HasPrefix(strings.ToUpper(diag.WinStation), "RDP-") {
		return "无法采集画面：被控电脑当前运行在 Windows 远程桌面（RDP）会话中（RDP 虚拟显卡不支持硬编抓屏，且窗口最小化或关闭后会暂停画面输出）。请在被控电脑本机桌面解锁运行邻桌，或在 RDP 中以管理员运行 tscon 命令切回本机控制台。"
	}
	if (diag.HasSessionIDs && diag.Monitors == 0) || noDXGI {
		return "无法采集画面：被控电脑未检测到可用的显卡显示输出（可能未接显示器、已合盖/熄屏，或刚关闭远程桌面后尚未在本机解锁）。请连接并点亮显示器（无显示器主机需插 HDMI/DP 显卡欺骗器或安装虚拟显示器驱动），并确认本机已解锁。"
	}
	if accessDenied {
		return "无法采集画面：Windows 拒绝了屏幕采集访问（DXGI Access Denied / Error 5）。如果被控电脑已锁屏，请检查邻桌设置「Windows 锁屏与无人值守」里的服务状态。桌面已解锁时，请检查显示器输出，并确认 Windows 远程桌面（RDP）会话是否仍在使用。"
	}
	return "无法采集画面：请确认被控电脑已解锁并保持亮屏，可在设置「全网诊断日志」查看详细采集报错。"
}

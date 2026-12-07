package capture

import (
	"errors"
	"strings"
	"testing"
)

func TestDescribeCaptureFailure(t *testing.T) {
	accessErr := errors.New("start desktop capture: [Parsed_ddagrab_0] Desktop duplication access denied; [in#0/gdigrab] Failed to capture image (error 5)")
	noDXGIErr := errors.New("start desktop capture: [Parsed_ddagrab_0] Failed to enumerate DXGI output 0; [in#0/gdigrab] Failed to capture image (error 5)")

	tests := []struct {
		name string
		diag DesktopDiag
		err  error
		want string
	}{
		{
			name: "WTS disconnected RDP session after closing mstsc",
			diag: DesktopDiag{HasSessionIDs: true, SessionID: 1, ConsoleSessionID: 1, Disconnected: true, ConnectState: "disconnected"},
			err:  noDXGIErr,
			want: "tscon 1 /dest:console",
		},
		{
			name: "disconnected RDP session by session ID mismatch",
			diag: DesktopDiag{HasSessionIDs: true, SessionID: 2, ConsoleSessionID: 1, RemoteSession: true},
			err:  accessErr,
			want: "Windows 远程桌面（RDP）会话中",
		},
		{
			name: "switched user non-console session",
			diag: DesktopDiag{HasSessionIDs: true, SessionID: 2, ConsoleSessionID: 1},
			err:  accessErr,
			want: "不在前台登录桌面中",
		},
		{
			name: "locked screen or UAC",
			diag: DesktopDiag{HasSessionIDs: true, SessionID: 1, ConsoleSessionID: 1, Locked: true, DesktopName: "Winlogon"},
			err:  accessErr,
			want: "Windows 锁屏与无人值守",
		},
		{
			name: "secure desktop name unavailable while access is denied",
			diag: DesktopDiag{HasSessionIDs: true, SessionID: 1, ConsoleSessionID: 1, Locked: true, DesktopError: "Access is denied."},
			err:  accessErr,
			want: "检查被控服务是否就绪",
		},
		{
			name: "screen saver",
			diag: DesktopDiag{HasSessionIDs: true, SessionID: 1, ConsoleSessionID: 1, Locked: true, DesktopName: "Screen-saver"},
			err:  accessErr,
			want: "屏保状态",
		},
		{
			name: "active RDP session",
			diag: DesktopDiag{HasSessionIDs: true, SessionID: 2, ConsoleSessionID: 2, RemoteSession: true, WinStation: "RDP-Tcp#0", Monitors: 1},
			err:  accessErr,
			want: "RDP 虚拟显卡不支持硬编抓屏",
		},
		{
			name: "headless console with no DXGI output",
			diag: DesktopDiag{HasSessionIDs: true, SessionID: 1, ConsoleSessionID: 1, WinStation: "Console", ConnectState: "active", Monitors: 1, DesktopName: "Default"},
			err:  noDXGIErr,
			want: "显卡欺骗器",
		},
		{
			name: "no monitors attached",
			diag: DesktopDiag{HasSessionIDs: true, SessionID: 1, ConsoleSessionID: 1, Monitors: 0},
			err:  accessErr,
			want: "未检测到可用的显卡显示输出",
		},
		{
			name: "generic access denied",
			diag: DesktopDiag{HasSessionIDs: true, SessionID: 1, ConsoleSessionID: 1, Monitors: 1, DesktopName: "Default"},
			err:  accessErr,
			want: "DXGI Access Denied / Error 5",
		},
		{
			name: "non access denied failure",
			diag: DesktopDiag{HasSessionIDs: true, SessionID: 1, ConsoleSessionID: 1, Monitors: 1, DesktopName: "Default"},
			err:  errors.New("encoder crashed"),
			want: "全网诊断日志",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := describeCaptureFailure(tc.diag, tc.err)
			if !strings.Contains(got, tc.want) {
				t.Fatalf("describeCaptureFailure() = %q, want substring %q", got, tc.want)
			}
		})
	}
}

func TestDesktopDiagFormat(t *testing.T) {
	d := DesktopDiag{
		Width:            2560,
		Height:           1440,
		Monitors:         1,
		WinStation:       "RDP-Tcp#0",
		ConnectState:     "disconnected",
		Disconnected:     true,
		DesktopName:      "Default",
		RemoteSession:    true,
		HasSessionIDs:    true,
		SessionID:        2,
		ConsoleSessionID: 1,
		Adapters:         []string{"NVIDIA GeForce RTX 4070", "Microsoft Remote Display Adapter"},
	}
	got := d.Format()
	for _, want := range []string{"2560x1440", "monitors=1", "station=RDP-Tcp#0", "state=disconnected", "desktop=Default", "rdp=true", "session=2/console=1", "NVIDIA GeForce RTX 4070"} {
		if !strings.Contains(got, want) {
			t.Fatalf("Format() = %q, missing %q", got, want)
		}
	}
}

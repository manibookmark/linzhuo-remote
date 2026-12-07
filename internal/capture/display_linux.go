package capture

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jezek/xgb"

	"lanremote/internal/linuxdesktop"
)

// x11Screen reads the dimensions of the same root window used by input.
func x11Screen() (display string, width, height int, err error) {
	display, err = linuxdesktop.X11Display()
	if err != nil {
		return
	}
	conn, err := xgb.NewConnDisplay(display)
	if err != nil {
		return "", 0, 0, fmt.Errorf("无法访问 X11 显示 %s，请从已登录的本机桌面启动邻桌：%w", display, err)
	}
	defer conn.Close()
	width, height, err = linuxdesktop.RootGeometry(conn)
	return
}

func PrimaryDisplayInfo() (int, int, string) {
	_, w, h, _ := x11Screen()
	return w, h, "software"
}

func preparePlatformCapture(c *Config) error {
	if c.Display != "0" {
		return errors.New("Linux 被控端使用当前 DISPLAY 对应的整个 X11 屏幕")
	}
	display, w, h, err := x11Screen()
	if err != nil {
		return err
	}
	c.Display = display
	c.x11Size = fmt.Sprintf("%dx%d", w, h)
	return nil
}

// CheckLinuxCapture checks the host capabilities without capturing a frame.
func CheckLinuxCapture(ctx context.Context, ffmpeg string) error {
	if _, _, _, err := x11Screen(); err != nil {
		return err
	}
	if ffmpeg == "" {
		ffmpeg = "ffmpeg"
	}
	probe, cancel := context.WithTimeout(ctx, startupTimeout)
	defer cancel()
	out, err := ffmpegCommand(probe, ffmpeg, "-hide_banner", "-devices").Output()
	if err != nil {
		return fmt.Errorf("无法调用 FFmpeg，请安装包含 x11grab 和 libx264 的发行版软件包：%w", err)
	}
	if !hasFFmpegInput(string(out), "x11grab") {
		return errors.New("当前 FFmpeg 缺少 x11grab 输入设备，无法采集 X11 桌面")
	}
	encoders, err := listEncodersCached(ctx, ffmpeg)
	if err != nil {
		return err
	}
	if !encoders["libx264"] {
		return errors.New("当前 FFmpeg 缺少 libx264 编码器，无法发送 H.264 画面")
	}
	return nil
}

func hasFFmpegInput(list, name string) bool {
	for _, line := range strings.Split(list, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && strings.HasPrefix(fields[0], "D") && fields[1] == name {
			return true
		}
	}
	return false
}

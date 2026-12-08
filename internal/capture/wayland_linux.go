package capture

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"lanremote/internal/linuxdesktop"
)

// CheckWaylandCapture checks the video pipeline before opening a portal prompt.
func CheckWaylandCapture(ctx context.Context) error {
	if _, err := exec.LookPath("gst-launch-1.0"); err != nil {
		return errors.New("Wayland 画面采集需要 GStreamer 工具 gst-launch-1.0")
	}
	probe, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if _, err := inspectPipeWireSource(probe); err != nil {
		return err
	}
	for _, element := range []string{"videorate", "videoconvert", "videoscale", "x264enc", "rtph264pay", "udpsink"} {
		if err := exec.CommandContext(probe, "gst-inspect-1.0", "--exists", element).Run(); err != nil {
			if probe.Err() != nil {
				return probe.Err()
			}
			return fmt.Errorf("Wayland 画面采集缺少 GStreamer 元素 %s，请安装相应插件", element)
		}
	}
	return nil
}

func inspectPipeWireSource(ctx context.Context) (string, error) {
	out, err := exec.CommandContext(ctx, "gst-inspect-1.0", "pipewiresrc").Output()
	if err != nil {
		return "", fmt.Errorf("无法检查 pipewiresrc，请安装 gst-inspect-1.0 和 GStreamer PipeWire 插件：%w", err)
	}
	properties := string(out)
	if !strings.Contains(properties, "keepalive-time") {
		return "", errors.New("当前 pipewiresrc 缺少 keepalive-time，请升级 GStreamer PipeWire 插件")
	}
	return properties, nil
}

// StartWayland encodes only the screencast stream selected in this portal session.
// Each encoder restart gets a new PipeWire connection to the authorized stream.
func StartWayland(ctx context.Context, config Config, session *linuxdesktop.PortalSession, write func([]byte) error) error {
	if session == nil || write == nil {
		return errors.New("Wayland 画面采集需要已授权的桌面会话和 RTP 接收端")
	}
	if err := config.normalize(); err != nil {
		return err
	}
	if config.Encoder != "auto" && config.Encoder != "libx264" && config.Encoder != "x264enc" {
		return fmt.Errorf("不支持的 Wayland 视频编码器 %q", config.Encoder)
	}
	switch config.H264Profile {
	case "", "baseline", "main", "high":
	default:
		return fmt.Errorf("不支持的 Wayland H.264 profile %q", config.H264Profile)
	}
	preflight, cancel := context.WithTimeout(ctx, startupTimeout)
	properties, err := inspectPipeWireSource(preflight)
	cancel()
	if err != nil {
		return err
	}
	target := "path=" + strconv.FormatUint(uint64(session.NodeID), 10)
	if session.Serial != 0 && strings.Contains(properties, "target-object") {
		target = "target-object=" + strconv.FormatUint(session.Serial, 10)
	} else if session.NodeID == 0 || session.NodeID == ^uint32(0) {
		return errors.New("桌面门户没有提供可用的 PipeWire 视频节点")
	}
	remote, err := session.OpenPipeWireRemote(ctx)
	if err != nil {
		return err
	}
	defer remote.Close()
	// fd=3 is the first ExtraFiles descriptor. Never connect to the default
	// PipeWire socket, which is outside this session's screen-selection grant.
	source := []string{"pipewiresrc", "fd=3", target, "do-timestamp=true", "always-copy=true", "keepalive-time=250"}
	return streamGStreamer(ctx, config, source, []*os.File{remote}, write)
}

func gstVideoArgs(c Config, source []string, port int) []string {
	args := append([]string{"-q"}, source...)
	// Fit the physical frame within the preset. The portal's logical size can
	// be smaller than the captured frame on a scaled display.
	evenRange := func(limit int) string {
		if limit < 4 {
			return "2"
		}
		return fmt.Sprintf("[2,%d,2]", limit-limit%2)
	}
	rawCaps := fmt.Sprintf("video/x-raw,format=I420,pixel-aspect-ratio=1/1,width=(int)%s,height=(int)%s",
		evenRange(c.Width), evenRange(c.Height))
	// Mutter supplies pixel dimensions but omits the pixel aspect ratio.
	// Pin square desktop pixels at the source before pipewiresrc can select
	// the lowest possible ratio (1/G_MAXINT) from the scaler's input caps.
	sourceCaps := "caps=video/x-raw,pixel-aspect-ratio=(fraction)1/1"
	// Mutter advertises a variable rate (0/1) and the monitor refresh rate.
	// Give x264enc the negotiated target so it can enforce the peer's H.264
	// level. The positive range also admits slower fixed-rate sources, and
	// drop-only keeps idle PipeWire frames at their actual timestamps.
	rateCaps := fmt.Sprintf("video/x-raw,framerate=(fraction){%d/1,[1/2147483647,%d/1]}", c.FPS, c.FPS)
	// drop-only keeps regular sources on the requested cadence, but counts
	// frames since the start of the stream. After an idle desktop it can pass
	// full monitor-rate motion for seconds to catch up. Bound that burst using
	// a moving average of three frame intervals before conversion and encoding.
	// Average mode keeps original timestamps and never duplicates slow frames.
	averagePeriod := fmt.Sprintf("average-period=%d", 3*time.Second.Nanoseconds()/int64(c.FPS))
	targetRate := fmt.Sprintf("video/x-raw,framerate=(fraction)%d/1", c.FPS)
	profile := c.H264Profile
	if profile == "" {
		profile = "baseline"
	}
	h264Caps := "video/x-h264,stream-format=byte-stream,alignment=au,profile=" + profile
	if level := c.H264Level; level != 0 {
		label := strconv.Itoa(level / 10)
		if level%10 != 0 {
			label += "." + strconv.Itoa(level%10)
		}
		h264Caps += ",level=(string)" + label
	}
	return append(args,
		"!", "capsfilter", sourceCaps,
		"!", "videorate", "drop-only=true", fmt.Sprintf("max-rate=%d", c.FPS), "!", rateCaps,
		"!", "videorate", averagePeriod, "!", targetRate,
		"!", "videoconvert", "!", "videoscale", "!", rawCaps,
		"!", "x264enc", "tune=zerolatency", "speed-preset=ultrafast", "bframes=0",
		fmt.Sprintf("bitrate=%d", c.BitrateKbps), fmt.Sprintf("key-int-max=%d", c.FPS*2),
		"!", h264Caps, "!", "rtph264pay", "config-interval=-1",
		fmt.Sprintf("pt=%d", payloadType), fmt.Sprintf("mtu=%d", packetSize),
		"!", "udpsink", "host=127.0.0.1", fmt.Sprintf("port=%d", port), "sync=false", "async=false")
}

func streamGStreamer(parent context.Context, config Config, source []string, files []*os.File, write func([]byte) error) error {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetReadBuffer(4 * 1024 * 1024)
	if err := conn.SetReadDeadline(time.Now().Add(2 * startupTimeout)); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	cmd := exec.CommandContext(ctx, "gst-launch-1.0", gstVideoArgs(config, source, conn.LocalAddr().(*net.UDPAddr).Port)...)
	cmd.ExtraFiles = files
	var stderr diagnosticTail
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动 GStreamer 画面采集失败：%w", err)
	}
	finished := make(chan error, 1)
	go func() {
		finished <- cmd.Wait()
		_ = conn.Close()
	}()
	packet := make([]byte, packetSize+1)
	for {
		var n int
		n, _, err = conn.ReadFromUDP(packet)
		if err != nil {
			break
		}
		if n < 12 || n > packetSize || packet[0]>>6 != 2 || packet[1]&0x7f != payloadType {
			continue
		}
		if err = write(packet[:n]); err != nil {
			break
		}
		if err = conn.SetReadDeadline(time.Now().Add(stallTimeout)); err != nil {
			break
		}
	}
	cancel()
	processErr := <-finished
	if parent.Err() != nil {
		return parent.Err()
	}
	if errors.Is(err, net.ErrClosed) && processErr != nil {
		err = processErr
	}
	return fmt.Errorf("GStreamer Wayland 画面采集已停止：%w %s", err, strings.TrimSpace(string(stderr)))
}

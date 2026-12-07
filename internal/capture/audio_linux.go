package capture

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

var ErrAudioDeviceChanged = errors.New("audio playback device changed")

func AudioAvailable() bool {
	_, err := pulseMonitor(context.Background())
	return err == nil
}

func pulseMonitor(ctx context.Context) (string, error) {
	probe, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	// Older PulseAudio releases lack "get-default-sink" but report it in "info".
	cmd := exec.CommandContext(probe, "pactl", "info")
	cmd.Env = append(cmd.Environ(), "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("无法查询 PulseAudio 播放设备，请检查 pactl 和桌面声音服务：%w", err)
	}
	for _, line := range strings.Split(string(out), "\n") {
		if name, ok := strings.CutPrefix(line, "Default Sink:"); ok && strings.TrimSpace(name) != "" {
			return strings.TrimSpace(name) + ".monitor", nil
		}
	}
	return "", errors.New("未检测到默认的 PulseAudio 播放设备")
}

// StreamAudio captures only the monitor of the current playback sink. A
// PulseAudio server or PipeWire's PulseAudio service can provide this source.
func StreamAudio(parent context.Context, ffmpeg string, write func([]byte) error) error {
	monitor, err := pulseMonitor(parent)
	if err != nil {
		return err
	}
	if ffmpeg == "" {
		ffmpeg = "ffmpeg"
	}
	conn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer conn.Close()
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	args := []string{"-hide_banner", "-loglevel", "warning", "-nostdin", "-f", "pulse",
		"-fragment_size", "3840", "-i", monitor, "-ar", "48000", "-ac", "2", "-c:a", "libopus",
		"-b:a", "96k", "-application", "lowdelay", "-frame_duration", "20", "-flush_packets", "1",
		"-rtpflags", "skip_rtcp", "-payload_type", strconv.Itoa(audioPayloadType), "-f", "rtp",
		fmt.Sprintf("rtp://%s?pkt_size=%d", conn.LocalAddr(), packetSize)}
	var stderr diagnosticTail
	cmd := ffmpegCommand(ctx, ffmpeg, args...)
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
		_ = conn.Close()
	}()
	transmitErr := transmitAudio(ctx, conn, write)
	cancel()
	processErr := <-done
	if err := parent.Err(); err != nil {
		return err
	}
	if !errors.Is(transmitErr, net.ErrClosed) {
		return transmitErr
	}
	if processErr != nil {
		return fmt.Errorf("FFmpeg 系统声音采集失败：%w: %s", processErr, strings.TrimSpace(string(stderr)))
	}
	return errors.New("FFmpeg 系统声音采集已结束")
}

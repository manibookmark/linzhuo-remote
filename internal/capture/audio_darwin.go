//go:build darwin

package capture

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// ErrAudioDeviceChanged indicates the host's audio pipeline reset so the session can reopen it.
var ErrAudioDeviceChanged = errors.New("audio playback device changed")

// AudioAvailable reports whether macOS system audio capture (ScreenCaptureKit, macOS 13+) is ready.
func AudioAvailable() bool {
	return sckAudioSupported()
}

// StreamAudio captures macOS system playback via ScreenCaptureKit (excludesCurrentProcessAudio=true)
// and streams low-latency 48 kHz stereo Opus RTP packets.
func StreamAudio(parent context.Context, ffmpeg string, write func([]byte) error) error {
	err := streamDarwinAudio(parent, ffmpeg, write, true)
	if err != nil && parent.Err() == nil && isUnsupportedWavMaxSize(err) {
		slog.Info("using raw loopback PCM with older FFmpeg on macOS")
		return streamDarwinAudio(parent, ffmpeg, write, false)
	}
	return err
}

func streamDarwinAudio(parent context.Context, ffmpeg string, write func([]byte) error, framed bool) error {
	if err := parent.Err(); err != nil {
		return err
	}
	if !sckAudioSupported() {
		return errors.New("macOS 系统声音采集需要 macOS 13.0 或更高版本")
	}
	if SessionAudioActive() {
		EnsurePlaybackOffCable()
	}

	sck, err := openSCKAudio()
	if err != nil {
		return fmt.Errorf("打开 macOS 系统声音采集失败：%w", err)
	}
	defer sck.Close()

	listener := net.ListenConfig{Control: configureLoopbackSocket}
	conn, err := listener.ListenPacket(parent, "udp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer conn.Close()

	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	closeSocket := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer closeSocket()
	closeSCK := context.AfterFunc(ctx, func() { sck.Close() })
	defer closeSCK()

	args := []string{"-hide_banner", "-loglevel", "warning", "-nostdin", "-fflags", "nobuffer"}
	if framed {
		const packetBytes = (48000 / 50) * 8 // 20 ms stereo f32le
		args = append(args, "-f", "wav", "-ignore_length", "1", "-max_size", strconv.Itoa(packetBytes))
	} else {
		args = append(args, "-f", "f32le", "-ar", "48000", "-ac", "2")
	}
	args = append(args,
		"-probesize", "32", "-analyzeduration", "0",
		"-i", "pipe:0",
		"-ar", "48000", "-ac", "2",
		"-c:a", "libopus", "-b:a", "96k", "-application", "lowdelay", "-frame_duration", "20",
		"-flush_packets", "1", "-rtpflags", "skip_rtcp",
		"-payload_type", strconv.Itoa(audioPayloadType),
		"-f", "rtp", fmt.Sprintf("rtp://%s?pkt_size=%d", conn.LocalAddr().String(), packetSize),
	)
	cmd := ffmpegCommand(ctx, ffmpeg, args...)
	var diagnostics diagnosticTail
	cmd.Stderr = &diagnostics
	pipe, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	defer pipe.Close()

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start Opus encoder: %w", err)
	}
	slog.Info("macOS ScreenCaptureKit system audio capture started", "rate", 48000, "channels", 2)

	process := make(chan error, 1)
	go func() {
		process <- cmd.Wait()
		cancel()
	}()
	transmit := make(chan error, 1)
	go func() {
		transmit <- transmitAudio(ctx, conn, write)
		cancel()
	}()

	// Pump SCK PCM into FFmpeg stdin while injecting 20 ms silence keepalive frames
	// during quiet periods so WebRTC NetEq maintains a steady RTP clock.
	var writeMu sync.Mutex
	var readErr error
	if framed {
		_, readErr = pipe.Write(loopbackWaveHeader(48000, 2, "f32le"))
	}
	var lastRealPCM atomic.Int64
	lastRealPCM.Store(time.Now().UnixNano())

	keepaliveDone := make(chan struct{})
	go func() {
		defer close(keepaliveDone)
		if readErr != nil {
			return
		}
		silence := make([]byte, (48000/50)*8) // 20 ms stereo f32le
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				if now.UnixNano()-lastRealPCM.Load() < int64(25*time.Millisecond) {
					continue
				}
				writeMu.Lock()
				_, wErr := pipe.Write(silence)
				writeMu.Unlock()
				if wErr != nil {
					cancel()
					return
				}
			}
		}
	}()

	buf := make([]byte, 32*1024)
	for readErr == nil && ctx.Err() == nil {
		n, rErr := sck.reader.Read(buf)
		if n > 0 {
			lastRealPCM.Store(time.Now().UnixNano())
			writeMu.Lock()
			_, wErr := pipe.Write(buf[:n])
			writeMu.Unlock()
			if wErr != nil {
				readErr = wErr
				break
			}
		}
		if rErr != nil {
			if !errors.Is(rErr, io.EOF) {
				readErr = rErr
			}
			break
		}
	}

	cancel()
	_ = pipe.Close()
	<-keepaliveDone
	processErr, transmitErr := <-process, <-transmit
	if parent.Err() != nil {
		return parent.Err()
	}
	if transmitErr != nil && !errors.Is(transmitErr, context.Canceled) {
		return transmitErr
	}
	if processErr != nil && len(diagnostics) != 0 {
		return fmt.Errorf("Opus encoder: %w: %s", processErr, diagnostics)
	}
	if readErr != nil && !errors.Is(readErr, context.Canceled) {
		return readErr
	}
	return errors.New("macOS system audio stream ended")
}

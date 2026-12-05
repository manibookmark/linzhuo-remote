// Package capture sends local desktop video as H.264 RTP from FFmpeg.
package capture

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	payloadType    = 96
	packetSize     = 1150
	startupTimeout = 8 * time.Second
	stallTimeout   = 5 * time.Second
)

// Config limits the encoded size. Capture always covers the selected display.
type Config struct {
	FFmpeg      string
	Encoder     string
	Display     string
	Width       int
	Height      int
	FPS         int
	BitrateKbps int
	H264Level   int
	nativeSize  bool
}

// Start streams RTP until FFmpeg stops, write fails, or the context is canceled.
// The callback is synchronous and must copy the packet if it keeps it after returning.
func Start(ctx context.Context, config Config, write func([]byte) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if write == nil {
		return errors.New("capture requires a packet callback")
	}
	if err := config.normalize(); err != nil {
		return err
	}

	candidates := encoderCandidates(runtime.GOOS)
	if len(candidates) == 0 {
		return fmt.Errorf("screen capture is unavailable on %s", runtime.GOOS)
	}
	if config.Encoder != "auto" {
		if _, supported := candidates[config.Encoder]; !supported {
			return fmt.Errorf("unsupported %s capture encoder %q", runtime.GOOS, config.Encoder)
		}
	}
	config.nativeSize = canCaptureAtNativeSize(config)

	available, err := listEncodersCached(ctx, config.FFmpeg)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return err
	}

	defer keepDisplayAwake()()
	defer beginLowLatencyTimer()()
	WakeDisplay()
	var order []encoderSettings
	for _, name := range encoderOrder(runtime.GOOS, config.Encoder) {
		if available[name] {
			for _, candidate := range candidates[name] {
				// Use zero-copy gpuFrames at native resolution and CUDA GPU scaling
				// when downscaling, avoiding unnecessary filter fallback probes.
				if runtime.GOOS == "windows" {
					if candidate.gpuFrames && !config.nativeSize {
						continue
					}
					if candidate.cudaScale && (config.nativeSize || cudaScaleBroken.Load()) {
						continue
					}
				}
				order = append(order, candidate)
			}
		}
	}
	if len(order) == 0 {
		return fmt.Errorf("FFmpeg has no usable H.264 encoder for %s (requested %s)", runtime.GOOS, config.Encoder)
	}
	var failures []error
	preferGDI := false
	wakeRetried := false
	for ctx.Err() == nil {
		progressed := false
		for _, encoder := range order {
			if preferGDI && !encoder.useGDI && runtime.GOOS == "windows" {
				continue
			}
			started, err := stream(ctx, config, encoder, write)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if started {
				progressed = true
				slog.Warn("desktop capture interrupted, restarting", "encoder", encoder.name, "gdi", encoder.useGDI, "err", err)
				// If ddagrab stalled or lost DXGI access, switch to gdigrab on retry.
				if !encoder.useGDI && runtime.GOOS == "windows" {
					preferGDI = true
				}
				break
			}
			failures = append(failures, err)
			if encoder.cudaScale {
				cudaScaleBroken.Store(true)
				slog.Warn("CUDA scaling unavailable, using CPU scaling from now on", "err", err)
			}
		}
		if !progressed {
			if preferGDI {
				preferGDI = false
				continue
			}
			joined := errors.Join(failures...)
			// If a sleeping unlocked monitor had not finished waking up yet,
			// nudge Windows once more and retry before giving up.
			if runtime.GOOS == "windows" && !wakeRetried && isAccessDeniedError(joined) {
				diag := DesktopDiagnostics()
				if !diag.Locked && !diag.DisconnectedSession() {
					wakeRetried = true
					failures = nil
					slog.Warn("capture access denied on unlocked desktop; waking display and retrying", "display", diag.Format())
					WakeDisplay()
					select {
					case <-ctx.Done():
						return ctx.Err()
					case <-time.After(450 * time.Millisecond):
					}
					continue
				}
			}
			return fmt.Errorf("start desktop capture: %w", joined)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
	return ctx.Err()
}

func (c *Config) normalize() error {
	if c.FFmpeg == "" {
		c.FFmpeg = "ffmpeg"
	}
	if c.Encoder == "" {
		c.Encoder = "auto"
	}
	if c.Display == "" {
		c.Display = "0"
	}
	display, err := strconv.ParseUint(c.Display, 10, 31)
	if err != nil {
		return errors.New("display must be a nonnegative integer")
	}
	c.Display = strconv.FormatUint(display, 10)
	if c.Width == 0 {
		c.Width = 1920
	}
	if c.Height == 0 {
		c.Height = 1080
	}
	if c.FPS == 0 {
		c.FPS = 30
	}
	if c.BitrateKbps == 0 {
		c.BitrateKbps = 10_000
	}
	if c.Width < 2 || c.Width > 8192 || c.Height < 2 || c.Height > 8192 {
		return errors.New("capture dimensions must be between 2 and 8192 pixels")
	}
	if c.FPS < 1 || c.FPS > 240 {
		return errors.New("capture FPS must be between 1 and 240")
	}
	if c.BitrateKbps < 100 || c.BitrateKbps > 200_000 {
		return errors.New("capture bitrate must be between 100 and 200000 kbps")
	}
	switch c.H264Level {
	case 0, 31, 40, 42, 52:
	default:
		return errors.New("unsupported H.264 capture level")
	}
	return nil
}

var (
	encoderCacheMu sync.Mutex
	encoderCache   = map[string]map[string]bool{}
	// cudaScaleBroken remembers that GPU scaling failed on this machine so
	// later restarts go straight to the working pipeline.
	cudaScaleBroken atomic.Bool
)

// listEncodersCached runs `ffmpeg -encoders` once per FFmpeg binary so
// reconnects and adaptive bitrate restarts do not pay the probe cost again.
func listEncodersCached(ctx context.Context, ffmpeg string) (map[string]bool, error) {
	encoderCacheMu.Lock()
	cached, ok := encoderCache[ffmpeg]
	encoderCacheMu.Unlock()
	if ok {
		return cached, nil
	}
	probeCtx, cancelProbe := context.WithTimeout(ctx, startupTimeout)
	encoders, err := ffmpegCommand(probeCtx, ffmpeg, "-hide_banner", "-encoders").Output()
	cancelProbe()
	if err != nil {
		return nil, fmt.Errorf("list FFmpeg encoders using %q: %w", ffmpeg, err)
	}
	available := listedEncoders(string(encoders))
	encoderCacheMu.Lock()
	encoderCache[ffmpeg] = available
	encoderCacheMu.Unlock()
	return available, nil
}

func listedEncoders(output string) map[string]bool {
	encoders := make(map[string]bool)
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && len(fields[0]) == 6 && fields[0][0] == 'V' && fields[1] != "=" {
			encoders[fields[1]] = true
		}
	}
	return encoders
}

func stream(ctx context.Context, config Config, encoder encoderSettings, write func([]byte) error) (bool, error) {
	listener := net.ListenConfig{Control: configureLoopbackSocket}
	conn, err := listener.ListenPacket(ctx, "udp4", "127.0.0.1:0")
	if err != nil {
		return false, fmt.Errorf("listen for FFmpeg RTP: %w", err)
	}
	defer conn.Close()
	// Absorb large IDR keyframe bursts without dropping packets on loopback.
	_ = conn.(*net.UDPConn).SetReadBuffer(4 * 1024 * 1024)
	if err := conn.SetReadDeadline(time.Now().Add(startupTimeout)); err != nil {
		return false, err
	}

	processCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var stderr diagnosticTail
	args := ffmpegArgs(runtime.GOOS, config, encoder, conn.LocalAddr().String())
	slog.Info("starting FFmpeg capture", "bin", config.FFmpeg, "encoder", encoder.name, "gdi", encoder.useGDI, "native", config.nativeSize, "args", strings.Join(args, " "))
	cmd := ffmpegCommand(processCtx, config.FFmpeg, args...)
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return false, fmt.Errorf("start FFmpeg (%s): %w", encoder.name, err)
	}
	attachFFmpegProcess(cmd)
	finished := make(chan error, 1)
	go func() {
		finished <- cmd.Wait()
		_ = conn.Close()
	}()
	var readErr, writeErr error
	started := false
	packet := make([]byte, packetSize+1)
	for {
		size, _, err := conn.ReadFrom(packet)
		if err != nil {
			readErr = err
			break
		}
		if size < 12 || size > packetSize || packet[0]>>6 != 2 || packet[1]&0x7f != payloadType {
			continue
		}
		if !started {
			started = true
			slog.Info("desktop capture started", "encoder", encoder.name, "gpu_frames", encoder.gpuFrames, "gdi", encoder.useGDI)
		}
		if err := conn.SetReadDeadline(time.Now().Add(stallTimeout)); err != nil {
			readErr = err
			break
		}
		if err := write(packet[:size]); err != nil {
			writeErr = err
			break
		}
	}
	cancel()
	processErr := <-finished
	if ctx.Err() != nil {
		return started, ctx.Err()
	}
	if writeErr != nil {
		return started, fmt.Errorf("deliver RTP packet: %w", writeErr)
	}
	if errors.Is(readErr, net.ErrClosed) {
		readErr = processErr
		if readErr == nil {
			readErr = errors.New("FFmpeg exited")
		}
	}
	if !started {
		if netErr, ok := readErr.(net.Error); ok && netErr.Timeout() {
			readErr = fmt.Errorf("no RTP packets within %s: %w", startupTimeout, readErr)
		}
	}
	diagnostics := strings.TrimSpace(string(stderr))
	if diagnostics != "" {
		return started, fmt.Errorf("FFmpeg (%s): %w\n%s", encoder.name, readErr, diagnostics)
	}
	return started, fmt.Errorf("FFmpeg (%s): %w", encoder.name, readErr)
}

// diagnosticTail keeps the most recent FFmpeg messages without growing with the session.
type diagnosticTail []byte

func ffmpegCommand(ctx context.Context, filename string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, filename, args...)
	configureFFmpegProcess(cmd)
	return cmd
}

func (tail *diagnosticTail) Write(p []byte) (int, error) {
	const limit = 4096
	n := len(p)
	if n >= limit {
		*tail = append((*tail)[:0], p[n-limit:]...)
		return n, nil
	}
	if discard := len(*tail) + n - limit; discard > 0 {
		*tail = (*tail)[:copy(*tail, (*tail)[discard:])]
	}
	*tail = append(*tail, p...)
	return n, nil
}

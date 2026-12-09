package capture

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"github.com/go-ole/go-ole"
	"github.com/moutend/go-wca/pkg/wca"
	"golang.org/x/sys/windows"
)

// ErrAudioDeviceChanged indicates Windows' default playback device changed or
// the WASAPI endpoint was invalidated so callers can reopen capture seamlessly.
var ErrAudioDeviceChanged = errors.New("audio playback device changed")

func AudioAvailable() bool { return true }

// StreamAudio captures the default Windows playback endpoint and emits Opus RTP.
func StreamAudio(parent context.Context, ffmpeg string, write func([]byte) error) error {
	defer beginLowLatencyTimer()()
	err := streamWindowsAudio(parent, ffmpeg, write, true)
	// Older user-supplied FFmpeg builds lack the WAV demuxer's max_size option.
	if err != nil && parent.Err() == nil && isUnsupportedWavMaxSize(err) {
		slog.Info("using raw loopback PCM with older FFmpeg")
		return streamWindowsAudio(parent, ffmpeg, write, false)
	}
	return err
}

func streamWindowsAudio(parent context.Context, ffmpeg string, write func([]byte) error, framed bool) error {
	if err := parent.Err(); err != nil {
		return err
	}
	if SessionAudioActive() {
		EnsurePlaybackOffCable()
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := ole.CoInitializeEx(0, ole.COINIT_MULTITHREADED); err != nil {
		var result *ole.OleError
		if !errors.As(err, &result) || result.Code() != 1 { // S_FALSE is a successful repeated initialization.
			return fmt.Errorf("initialize Windows audio: %w", err)
		}
	}
	defer ole.CoUninitialize()
	endpoint, err := openAudioEndpoint()
	if err != nil {
		return err
	}
	defer endpoint.enumerator.Release()
	defer endpoint.client.Release()
	defer endpoint.capture.Release()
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

	args := []string{"-hide_banner", "-loglevel", "warning", "-nostdin", "-fflags", "nobuffer"}
	if framed {
		packetBytes := endpoint.rate / 50 * loopbackWaveFrameBytes(endpoint.format, endpoint.channels)
		slog.Info("starting Windows system audio encoder", "input", "wav", "pcmPacketBytes", packetBytes, "opusFrameMs", 20)
		args = append(args, "-f", "wav", "-ignore_length", "1", "-max_size", strconv.Itoa(packetBytes))
	} else {
		args = append(args, "-f", endpoint.format, "-ar", strconv.Itoa(endpoint.rate), "-ac", strconv.Itoa(endpoint.channels))
	}
	args = append(args,
		"-probesize", "32", "-analyzeduration", "0", "-i", "pipe:0", "-ar", "48000", "-ac", "2",
		"-c:a", "libopus", "-b:a", "96k", "-application", "lowdelay", "-frame_duration", "20",
		"-flush_packets", "1", "-rtpflags", "skip_rtcp", "-payload_type", strconv.Itoa(audioPayloadType),
		"-f", "rtp", fmt.Sprintf("rtp://%s?pkt_size=%d", conn.LocalAddr().String(), packetSize))
	cmd := ffmpegCommand(ctx, ffmpeg, args...)
	var diagnostics diagnosticTail
	cmd.Stderr = &diagnostics
	pipe, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	defer pipe.Close()
	if err := endpoint.client.Start(); err != nil {
		return fmt.Errorf("start Windows audio playback capture: %w", err)
	}
	defer endpoint.client.Stop()
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start Opus encoder: %w", err)
	}
	attachFFmpegProcess(cmd)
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
	var out io.Writer = pipe
	var readErr error
	if framed {
		_, readErr = pipe.Write(loopbackWaveHeader(endpoint.rate, endpoint.channels, endpoint.format))
		if endpoint.format[0] == 's' {
			out = &floatPCMWriter{dst: pipe, sampleBytes: endpoint.frameBytes / endpoint.channels}
		}
	}
	if readErr == nil {
		readErr = endpoint.copyPCM(ctx, out)
	}
	cancel()
	_ = pipe.Close()
	processErr, transmitErr := <-process, <-transmit
	if parent.Err() != nil {
		return parent.Err()
	}
	if errors.Is(readErr, ErrAudioDeviceChanged) {
		return readErr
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
	return errors.New("Windows audio stream ended")
}

type audioEndpoint struct {
	enumerator                 *wca.IMMDeviceEnumerator
	client                     *wca.IAudioClient
	capture                    *wca.IAudioCaptureClient
	deviceID                   string
	deviceName                 string
	cableRenderID              string
	format                     string
	rate, channels, frameBytes int
}

func isAudioDeviceInvalidated(err error) bool {
	var oleErr *ole.OleError
	if !errors.As(err, &oleErr) {
		return false
	}
	switch uint32(oleErr.Code()) {
	case 0x88890004, // AUDCLNT_E_DEVICE_INVALIDATED
		0x8889000f, // AUDCLNT_E_ENDPOINT_CREATE_FAILED
		0x88890010, // AUDCLNT_E_SERVICE_NOT_RUNNING
		0x88890017: // AUDCLNT_E_RESOURCES_INVALIDATED
		return true
	}
	return false
}

func openAudioEndpoint() (*audioEndpoint, error) {
	const inprocServer = 1
	var enumerator *wca.IMMDeviceEnumerator
	if err := wca.CoCreateInstance(wca.CLSID_MMDeviceEnumerator, 0, inprocServer, wca.IID_IMMDeviceEnumerator, &enumerator); err != nil {
		return nil, fmt.Errorf("open Windows audio devices: %w", err)
	}
	var endpoint *audioEndpoint
	defer func() {
		if endpoint == nil {
			enumerator.Release()
		}
	}()
	var device *wca.IMMDevice
	if err := enumerator.GetDefaultAudioEndpoint(wca.ERender, wca.EConsole, &device); err != nil {
		if isAudioDeviceInvalidated(err) {
			return nil, fmt.Errorf("%w: %v", ErrAudioDeviceChanged, err)
		}
		return nil, fmt.Errorf("open the default playback device: %w", err)
	}
	var deviceID string
	_ = device.GetId(&deviceID)
	deviceName := endpointFriendlyName(device)
	defer device.Release()
	var client *wca.IAudioClient
	if err := device.Activate(wca.IID_IAudioClient, inprocServer, nil, &client); err != nil {
		if isAudioDeviceInvalidated(err) {
			return nil, fmt.Errorf("%w: %v", ErrAudioDeviceChanged, err)
		}
		return nil, fmt.Errorf("activate the playback device: %w", err)
	}
	defer func() {
		if endpoint == nil {
			client.Release()
		}
	}()
	var wave *wca.WAVEFORMATEX
	if err := client.GetMixFormat(&wave); err != nil {
		if isAudioDeviceInvalidated(err) {
			return nil, fmt.Errorf("%w: %v", ErrAudioDeviceChanged, err)
		}
		return nil, fmt.Errorf("get the playback format: %w", err)
	}
	if wave == nil {
		return nil, errors.New("the playback device has no mix format")
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(wave))
	format, err := audioPCMFormat(wave)
	if err != nil {
		return nil, err
	}
	const sharedMode = 0
	if err := client.Initialize(sharedMode, wca.AUDCLNT_STREAMFLAGS_LOOPBACK|wca.AUDCLNT_STREAMFLAGS_NOPERSIST, 1_000_000, 0, wave, nil); err != nil {
		if isAudioDeviceInvalidated(err) {
			return nil, fmt.Errorf("%w: %v", ErrAudioDeviceChanged, err)
		}
		return nil, fmt.Errorf("initialize playback loopback: %w", err)
	}
	var capture *wca.IAudioCaptureClient
	if err := client.GetService(wca.IID_IAudioCaptureClient, &capture); err != nil {
		if isAudioDeviceInvalidated(err) {
			return nil, fmt.Errorf("%w: %v", ErrAudioDeviceChanged, err)
		}
		return nil, fmt.Errorf("open the playback loopback buffer: %w", err)
	}
	cableRenderID := ""
	if info, ok := matchVirtualMicPair(listEndpoints(enumerator, wca.ERender), listEndpoints(enumerator, wca.ECapture)); ok {
		cableRenderID = info.RenderID
	}
	slog.Info("system audio playback capture opened", "device", deviceName, "rate", wave.NSamplesPerSec, "channels", wave.NChannels, "format", format)
	endpoint = &audioEndpoint{
		enumerator:    enumerator,
		client:        client,
		capture:       capture,
		deviceID:      deviceID,
		deviceName:    deviceName,
		cableRenderID: cableRenderID,
		format:        format,
		rate:          int(wave.NSamplesPerSec),
		channels:      int(wave.NChannels),
		frameBytes:    int(wave.NBlockAlign),
	}
	return endpoint, nil
}

func audioPCMFormat(wave *wca.WAVEFORMATEX) (string, error) {
	if wave.NChannels == 0 || wave.NChannels > 8 || wave.NSamplesPerSec < 8000 || wave.NSamplesPerSec > 384000 ||
		wave.WBitsPerSample%8 != 0 || wave.NBlockAlign != wave.NChannels*(wave.WBitsPerSample/8) {
		return "", errors.New("unsupported Windows playback sample layout")
	}
	tag := wave.WFormatTag
	if tag == 0xfffe && wave.CbSize >= 22 { // WAVEFORMATEXTENSIBLE embeds the PCM/float subformat GUID at byte 24.
		bytes := unsafe.Slice((*byte)(unsafe.Pointer(wave)), 40)
		tag = binary.LittleEndian.Uint16(bytes[24:26])
	}
	switch {
	case tag == 3 && (wave.WBitsPerSample == 32 || wave.WBitsPerSample == 64):
		return fmt.Sprintf("f%dle", wave.WBitsPerSample), nil
	case tag == 1 && (wave.WBitsPerSample == 16 || wave.WBitsPerSample == 24 || wave.WBitsPerSample == 32):
		return fmt.Sprintf("s%dle", wave.WBitsPerSample), nil
	default:
		return "", errors.New("unsupported Windows playback sample format")
	}
}

func (a *audioEndpoint) copyPCM(ctx context.Context, output io.Writer) error {
	// 5 ms divides the 20 ms Opus cadence evenly so silence keepalive packets do
	// not alternate between 16 ms and 24 ms intervals in NetEq.
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	var pcm []byte
	// WASAPI loopback emits zero packets when no host app plays sound. Feed
	// real-time 20 ms silence frames after brief idle periods so Opus and
	// WebRTC NetEq keep a continuous RTP clock across long quiet stretches.
	silenceChunk := make([]byte, max(a.rate/50, 1)*a.frameBytes)
	lastPCM := time.Now()
	nextSilence := lastPCM
	idle := false
	lastDeviceCheck := lastPCM

	for ctx.Err() == nil {
		now := time.Now()
		if a.enumerator != nil && a.deviceID != "" && now.Sub(lastDeviceCheck) >= time.Second {
			lastDeviceCheck = now
			if cur := defaultEndpointID(a.enumerator, wca.ERender, wca.EConsole); cur != "" && !strings.EqualFold(cur, a.deviceID) {
				slog.Info("system audio default playback device changed; reopening capture", "from", a.deviceName)
				return ErrAudioDeviceChanged
			}
			if SessionAudioActive() && a.cableRenderID != "" {
				for _, role := range []uint32{wca.EConsole, wca.EMultimedia, wca.ECommunications} {
					if strings.EqualFold(defaultEndpointID(a.enumerator, wca.ERender, role), a.cableRenderID) {
						slog.Info("system audio default playback reverted to virtual mic cable; restoring routing")
						return ErrAudioDeviceChanged
					}
				}
			}
		}
		var frames uint32
		if err := a.capture.GetNextPacketSize(&frames); err != nil {
			if isAudioDeviceInvalidated(err) {
				return fmt.Errorf("%w: %v", ErrAudioDeviceChanged, err)
			}
			return err
		}
		if frames == 0 {
			// WASAPI shared-mode periods are ~10 ms; waiting 25 ms avoids inserting
			// silence between active packets while preventing a 50+ ms gap that
			// inflates WebRTC NetEq's audio jitter buffer when playback stops.
			if !idle && now.Sub(lastPCM) >= 25*time.Millisecond {
				idle = true
				nextSilence = now
			}
			if idle && !now.Before(nextSilence) {
				if _, err := output.Write(silenceChunk); err != nil {
					return err
				}
				nextSilence = nextSilence.Add(20 * time.Millisecond)
				if now.Sub(nextSilence) > 100*time.Millisecond {
					nextSilence = now
				}
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-ticker.C:
				continue
			}
		}
		idle = false
		lastPCM = now

		var data *byte
		var flags uint32
		var position, clock uint64
		if err := a.capture.GetBuffer(&data, &frames, &flags, &position, &clock); err != nil {
			if isAudioDeviceInvalidated(err) {
				return fmt.Errorf("%w: %v", ErrAudioDeviceChanged, err)
			}
			return err
		}
		if frames > uint32(a.rate) {
			_ = a.capture.ReleaseBuffer(frames)
			return errors.New("Windows audio buffer is larger than one second")
		}
		size := int(frames) * a.frameBytes
		if cap(pcm) < size {
			pcm = make([]byte, size)
		}
		pcm = pcm[:size]
		if flags&wca.AUDCLNT_BUFFERFLAGS_SILENT != 0 || data == nil {
			clear(pcm)
		} else {
			copy(pcm, unsafe.Slice(data, size))
		}
		if err := a.capture.ReleaseBuffer(frames); err != nil {
			if isAudioDeviceInvalidated(err) {
				return fmt.Errorf("%w: %v", ErrAudioDeviceChanged, err)
			}
			return err
		}
		if _, err := output.Write(pcm); err != nil {
			return err
		}
	}
	return ctx.Err()
}

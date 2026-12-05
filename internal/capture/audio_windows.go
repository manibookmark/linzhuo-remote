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

const audioPayloadType = 111

func AudioAvailable() bool { return true }

// StreamAudio captures the default Windows playback endpoint and emits Opus RTP.
func StreamAudio(parent context.Context, ffmpeg string, write func([]byte) error) error {
	if err := parent.Err(); err != nil {
		return err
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

	args := []string{"-hide_banner", "-loglevel", "warning", "-nostdin", "-f", endpoint.format,
		"-ar", strconv.Itoa(endpoint.rate), "-ac", strconv.Itoa(endpoint.channels),
		"-probesize", "32", "-analyzeduration", "0", "-i", "pipe:0", "-ar", "48000", "-ac", "2",
		"-c:a", "libopus", "-b:a", "96k", "-application", "lowdelay", "-frame_duration", "20",
		"-flush_packets", "1", "-rtpflags", "skip_rtcp", "-payload_type", strconv.Itoa(audioPayloadType),
		"-f", "rtp", fmt.Sprintf("rtp://%s?pkt_size=%d", conn.LocalAddr().String(), packetSize)}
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
	readErr := endpoint.copyPCM(ctx, pipe)
	cancel()
	_ = pipe.Close()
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
	return errors.New("Windows audio stream ended")
}

type audioEndpoint struct {
	client                     *wca.IAudioClient
	capture                    *wca.IAudioCaptureClient
	format                     string
	rate, channels, frameBytes int
}

func openAudioEndpoint() (*audioEndpoint, error) {
	const inprocServer = 1
	var enumerator *wca.IMMDeviceEnumerator
	if err := wca.CoCreateInstance(wca.CLSID_MMDeviceEnumerator, 0, inprocServer, wca.IID_IMMDeviceEnumerator, &enumerator); err != nil {
		return nil, fmt.Errorf("open Windows audio devices: %w", err)
	}
	defer enumerator.Release()
	var device *wca.IMMDevice
	if err := enumerator.GetDefaultAudioEndpoint(wca.ERender, wca.EConsole, &device); err != nil {
		return nil, fmt.Errorf("open the default playback device: %w", err)
	}
	// If the default playback device is the exact virtual audio cable used to
	// inject the controller's remote microphone, pick another playback endpoint
	// instead so the controller's own voice never echoes back through loopback.
	if micInfo, ok := findVirtualMicCOM(); ok {
		var defID string
		_ = device.GetId(&defID)
		if strings.EqualFold(defID, micInfo.RenderID) {
			if alt := findNonCablePlaybackDevice(enumerator, micInfo.RenderID); alt != nil {
				slog.Info("default playback is virtual mic cable; capturing system audio from alternate speaker to avoid feedback", "cable", micInfo.RenderName)
				device.Release()
				device = alt
			} else {
				device.Release()
				return nil, errors.New("default playback device is the virtual mic cable; no separate speaker available")
			}
		}
	}
	defer device.Release()
	var client *wca.IAudioClient
	if err := device.Activate(wca.IID_IAudioClient, inprocServer, nil, &client); err != nil {
		return nil, fmt.Errorf("activate the playback device: %w", err)
	}
	var endpoint *audioEndpoint
	defer func() {
		if endpoint == nil {
			client.Release()
		}
	}()
	var wave *wca.WAVEFORMATEX
	if err := client.GetMixFormat(&wave); err != nil {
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
		return nil, fmt.Errorf("initialize playback loopback: %w", err)
	}
	var capture *wca.IAudioCaptureClient
	if err := client.GetService(wca.IID_IAudioCaptureClient, &capture); err != nil {
		return nil, fmt.Errorf("open the playback loopback buffer: %w", err)
	}
	endpoint = &audioEndpoint{client: client, capture: capture, format: format, rate: int(wave.NSamplesPerSec),
		channels: int(wave.NChannels), frameBytes: int(wave.NBlockAlign)}
	return endpoint, nil
}

func findNonCablePlaybackDevice(enumerator *wca.IMMDeviceEnumerator, skipID string) *wca.IMMDevice {
	var bestID string
	bestScore := 0
	for _, ep := range listEndpoints(enumerator, wca.ERender) {
		if strings.EqualFold(ep.id, skipID) {
			continue
		}
		low := strings.ToLower(ep.name)
		if strings.Contains(low, "vb-audio") || strings.Contains(low, "virtual audio cable") {
			continue
		}
		score := 2
		if strings.Contains(low, "virtual") || strings.Contains(low, "todesk") || strings.Contains(low, "uu远程") {
			score = 1
		}
		if score > bestScore {
			bestScore, bestID = score, ep.id
		}
	}
	if bestID == "" {
		return nil
	}
	dev, err := getDeviceByID(enumerator, wca.ERender, bestID)
	if err != nil {
		return nil
	}
	return dev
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
	ticker := time.NewTicker(8 * time.Millisecond)
	defer ticker.Stop()
	var pcm []byte
	for ctx.Err() == nil {
		var frames uint32
		if err := a.capture.GetNextPacketSize(&frames); err != nil {
			return err
		}
		if frames == 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-ticker.C:
				continue
			}
		}
		var data *byte
		var flags uint32
		var position, clock uint64
		if err := a.capture.GetBuffer(&data, &frames, &flags, &position, &clock); err != nil {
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
			return err
		}
		if _, err := output.Write(pcm); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func transmitAudio(ctx context.Context, conn net.PacketConn, write func([]byte) error) error {
	packet := make([]byte, packetSize+1)
	for {
		size, _, err := conn.ReadFrom(packet)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		if size >= 12 && size <= packetSize && packet[0]>>6 == 2 && packet[1]&0x7f == audioPayloadType {
			if err := write(packet[:size]); err != nil {
				return err
			}
		}
	}
}

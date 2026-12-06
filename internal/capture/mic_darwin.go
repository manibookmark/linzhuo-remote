//go:build darwin

package capture

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

// VirtualMicInfo describes a loopback virtual audio cable on macOS (BlackHole 2ch or VB-Cable).
type VirtualMicInfo struct {
	Name        string
	RenderID    string
	RenderName  string
	CaptureID   string
	CaptureName string
	deviceID    uint32
	sampleRate  int
}

func isMacVirtualCableDevice(d coreAudioDevice) (label string, priority int) {
	if d.InputChannels < 2 || d.OutputChannels < 2 {
		return "", 0
	}
	low := strings.ToLower(d.Name + " " + d.UID)
	switch {
	case strings.Contains(low, "blackhole 2ch"):
		return "BlackHole 2ch", 4
	case strings.Contains(low, "vb-cable") || strings.Contains(low, "vbcable"):
		return "VB-Cable", 3
	case strings.Contains(low, "blackhole"):
		return d.Name, 2
	case strings.Contains(low, "loopback audio"):
		return d.Name, 1
	default:
		return "", 0
	}
}

func probeMacVirtualMic() (info VirtualMicInfo, ok bool, isDefaultOutput bool, hasOtherOutput bool) {
	devices := caListDevices()
	bestPrio := 0
	var best coreAudioDevice
	var bestLabel string
	for _, d := range devices {
		label, prio := isMacVirtualCableDevice(d)
		if prio > bestPrio {
			bestPrio = prio
			best = d
			bestLabel = label
		}
	}
	if bestPrio == 0 {
		return VirtualMicInfo{}, false, false, false
	}
	rate := best.SampleRate
	if rate < 8000 || rate > 384000 {
		rate = 48000
	}
	info = VirtualMicInfo{
		Name:        bestLabel,
		RenderID:    strconv.FormatUint(uint64(best.ID), 10),
		RenderName:  best.Name,
		CaptureID:   strconv.FormatUint(uint64(best.ID), 10),
		CaptureName: best.Name,
		deviceID:    best.ID,
		sampleRate:  rate,
	}
	defOut := caGetDefaultOutputDevice()
	isDefaultOutput = defOut != 0 && defOut == best.ID
	for _, d := range devices {
		if d.OutputChannels >= 2 && d.ID != best.ID {
			if _, p := isMacVirtualCableDevice(d); p == 0 {
				hasOtherOutput = true
				break
			}
		}
	}
	return info, true, isDefaultOutput, hasOtherOutput
}

func macCableDefaultProblem(info VirtualMicInfo, hasSink bool) string {
	if hasSink {
		return fmt.Sprintf("本机的默认声音输出设备是「%s」，与虚拟麦克风是同一条线。请在 macOS「系统设置 → 声音 → 输出」中切回扬声器或耳机后重试。", info.Name)
	}
	return fmt.Sprintf("本机的默认声音输出设备是「%s」，且未检测到其他可用扬声器，暂无法同时使用远程语音输入。", info.Name)
}

func MicAvailable() bool {
	name, problem := MicStatus()
	return name != "" && problem == ""
}

func MicDeviceName() string {
	name, _ := MicStatus()
	return name
}

func MicStatus() (name, problem string) {
	info, ok, isDefaultOut, hasOther := probeMacVirtualMic()
	if !ok {
		return "", ""
	}
	if isDefaultOut && !hasOther {
		return info.Name, macCableDefaultProblem(info, false)
	}
	return info.Name, ""
}

func MicRenderDeviceID() string {
	info, ok := FindVirtualMic()
	if !ok {
		return ""
	}
	return info.RenderID
}

func FindVirtualMic() (VirtualMicInfo, bool) {
	info, ok, _, _ := probeMacVirtualMic()
	return info, ok
}

// MicSink decodes incoming Opus RTP packets from the controller and renders
// them into macOS's paired virtual loopback device (BlackHole 2ch / VB-Cable).
type MicSink struct {
	info       VirtualMicInfo
	cancel     context.CancelFunc
	udp        *net.UDPConn
	target     *net.UDPAddr
	done       chan struct{}
	closeOnce  sync.Once
	onFeedback func()

	rtpMu      sync.Mutex
	rtpInit    bool
	fixedSSRC  uint32
	lastInSSRC uint32
	seqOffset  uint16
	tsOffset   uint32
	lastOutSeq uint16
	lastOutTS  uint32
	lastPkt    time.Time
}

func StartMicSink(parent context.Context, ffmpeg string, onFeedback func()) (*MicSink, error) {
	if err := parent.Err(); err != nil {
		return nil, err
	}
	info, ok, isDefaultOut, hasOther := probeMacVirtualMic()
	if !ok {
		return nil, errors.New("未检测到 macOS 虚拟麦克风驱动（如 BlackHole 2ch），可在设置中一键安装")
	}
	if isDefaultOut && hasOther {
		EnsurePlaybackOffCable()
		info, ok, isDefaultOut, hasOther = probeMacVirtualMic()
	}
	if !ok {
		return nil, errors.New("未检测到 macOS 虚拟麦克风驱动（如 BlackHole 2ch）")
	}
	if isDefaultOut {
		return nil, errors.New(macCableDefaultProblem(info, hasOther))
	}

	probe, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return nil, fmt.Errorf("allocate mic RTP port: %w", err)
	}
	decPort := probe.LocalAddr().(*net.UDPAddr).Port
	_ = probe.Close()

	sender, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return nil, fmt.Errorf("open mic RTP sender: %w", err)
	}

	ctx, cancel := context.WithCancel(parent)
	sink := &MicSink{
		info:       info,
		cancel:     cancel,
		udp:        sender,
		target:     &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: decPort},
		done:       make(chan struct{}),
		onFeedback: onFeedback,
	}

	started := make(chan error, 1)
	go sink.run(ctx, ffmpeg, decPort, started)
	if err := <-started; err != nil {
		cancel()
		_ = sender.Close()
		<-sink.done
		return nil, err
	}
	return sink, nil
}

func (m *MicSink) WriteRTP(packet []byte) error {
	if len(packet) < 12 || packet[0]>>6 != 2 {
		return nil
	}
	select {
	case <-m.done:
		return io.ErrClosedPipe
	default:
	}
	buf := make([]byte, len(packet))
	copy(buf, packet)
	buf[1] = (buf[1] & 0x80) | audioPayloadType
	m.normalizeRTP(buf, time.Now())
	_, err := m.udp.WriteToUDP(buf, m.target)
	return err
}

func (m *MicSink) normalizeRTP(buf []byte, now time.Time) {
	seq := binary.BigEndian.Uint16(buf[2:4])
	ts := binary.BigEndian.Uint32(buf[4:8])
	ssrc := binary.BigEndian.Uint32(buf[8:12])
	m.rtpMu.Lock()
	defer m.rtpMu.Unlock()
	if !m.rtpInit {
		m.rtpInit = true
		m.fixedSSRC = ssrc
		m.lastInSSRC = ssrc
	} else if ssrc != m.lastInSSRC {
		const frameTicks = 960
		elapsedTicks := max(int64(frameTicks), now.Sub(m.lastPkt).Milliseconds()*48)
		m.lastInSSRC = ssrc
		m.seqOffset = m.lastOutSeq + 1 - seq
		m.tsOffset = m.lastOutTS + uint32(elapsedTicks) - ts
	}
	outSeq := seq + m.seqOffset
	outTS := ts + m.tsOffset
	binary.BigEndian.PutUint16(buf[2:4], outSeq)
	binary.BigEndian.PutUint32(buf[4:8], outTS)
	binary.BigEndian.PutUint32(buf[8:12], m.fixedSSRC)
	m.lastOutSeq, m.lastOutTS, m.lastPkt = outSeq, outTS, now
}

func (m *MicSink) Info() VirtualMicInfo { return m.info }
func (m *MicSink) Done() <-chan struct{} { return m.done }

func (m *MicSink) Close() {
	m.closeOnce.Do(func() {
		m.cancel()
		_ = m.udp.Close()
		<-m.done
	})
}

func (m *MicSink) run(ctx context.Context, ffmpeg string, decPort int, started chan<- error) {
	defer close(m.done)

	prevInput := caGetDefaultInputDevice()
	renderer, ok := caStartRender(m.info.deviceID, m.info.sampleRate)
	if !ok {
		started <- fmt.Errorf("无法打开虚拟麦克风设备 %s（请检查 CoreAudio 状态）", m.info.Name)
		return
	}
	defer renderer.Close()

	args := []string{
		"-hide_banner", "-loglevel", "warning",
		"-protocol_whitelist", "pipe,udp,rtp",
		"-fflags", "nobuffer", "-flags", "low_delay",
		"-probesize", "32", "-analyzeduration", "0",
		"-f", "sdp", "-i", "pipe:0",
		"-ar", strconv.Itoa(m.info.sampleRate), "-ac", "2",
		"-f", "f32le", "pipe:1",
	}
	cmd := ffmpegCommand(ctx, ffmpeg, args...)
	var diagnostics diagnosticTail
	cmd.Stderr = &diagnostics
	stdin, err := cmd.StdinPipe()
	if err != nil {
		started <- err
		return
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		started <- err
		return
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		started <- fmt.Errorf("start Opus mic decoder: %w", err)
		return
	}
	defer func() { _ = cmd.Wait() }()

	sdp := fmt.Sprintf("v=0\r\no=- 0 0 IN IP4 127.0.0.1\r\ns=linzhuo-mic\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\nm=audio %d RTP/AVP %d\r\na=rtpmap:%d opus/48000/2\r\n",
		decPort, audioPayloadType, audioPayloadType)
	if _, err := io.WriteString(stdin, sdp); err != nil {
		_ = stdin.Close()
		started <- fmt.Errorf("write mic SDP: %w", err)
		return
	}
	_ = stdin.Close()

	switchedDefault := false
	if prevInput != m.info.deviceID {
		if caSetDefaultInputDevice(m.info.deviceID) {
			switchedDefault = true
			slog.Info("macOS default input switched to virtual mic", "device", m.info.Name)
		}
	}
	defer func() {
		if switchedDefault && prevInput != 0 {
			caSetDefaultInputDevice(prevInput)
			slog.Info("macOS default input restored")
		}
	}()

	started <- nil

	// Read 20 ms chunks (stereo f32le = 8 bytes/frame), watch for acoustic howling,
	// and feed into the CoreAudio HALOutput ring buffer.
	chunkBytes := max(m.info.sampleRate/50, 1) * 8
	buf := make([]byte, chunkBytes)
	detector := newFeedbackDetector(45, 36, -6.5)
	for ctx.Err() == nil {
		n, err := io.ReadFull(stdout, buf)
		if n > 0 {
			if m.onFeedback != nil && detector.observe(pcmRMS(buf[:n], "f32le")) {
				slog.Warn("macOS virtual mic detected sustained acoustic feedback; stopping voice input")
				go m.onFeedback()
				return
			}
			renderer.Write(buf[:n])
		}
		if err != nil {
			return
		}
	}
}

package host

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"sync"
	"time"

	"github.com/pion/webrtc/v4"

	"lanremote/internal/capture"
	"lanremote/internal/input"
)

type session struct {
	host        *host
	id          string
	ctx         context.Context
	cancel      context.CancelFunc
	done        chan struct{}
	pc          *webrtc.PeerConnection
	track       *webrtc.TrackLocalStaticRTP
	audioTrack  *webrtc.TrackLocalStaticRTP
	audioMu     sync.Mutex
	audioRun    *sessionAudio
	audioClock  audioRTPClock
	connected   chan struct{}
	control     chan *webrtc.DataChannel
	channelMu   sync.Mutex
	controlSeen bool
	pointerSeen bool
	eventMu     sync.Mutex
	uploadMu    sync.Mutex
	shared      fileShare
	clipFiles   clipboardFileStore
	lastMotion  uint64
	lastControl uint64
	pendingMove *positionedEvent
	inputError  bool
	problem     string
	token       string
	source      netip.Addr
}

func h264CodecLine(config capture.Config) string {
	return fmt.Sprintf("level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e0%02x", config.H264Level)
}

func (s *session) negotiate(parent context.Context, offer webrtc.SessionDescription, config capture.Config) (webrtc.SessionDescription, error) {
	var empty webrtc.SessionDescription
	pc, err := s.host.api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return empty, err
	}
	s.pc = pc
	var connected sync.Once
	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		switch state {
		case webrtc.PeerConnectionStateConnected:
			connected.Do(func() { close(s.connected) })
		case webrtc.PeerConnectionStateDisconnected, webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed:
			s.cancel()
		}
	})
	pc.OnDataChannel(s.handleChannel)
	if err := pc.SetRemoteDescription(offer); err != nil {
		return empty, err
	}
	codec := webrtc.RTPCodecCapability{
		MimeType:    webrtc.MimeTypeH264,
		ClockRate:   90000,
		SDPFmtpLine: h264CodecLine(config),
	}
	s.track, err = webrtc.NewTrackLocalStaticRTP(codec, "desktop", "lanremote")
	if err != nil {
		return empty, err
	}
	sender, err := pc.AddTrack(s.track)
	if err != nil {
		return empty, err
	}
	go drainRTCP(sender)
	s.negotiateAudio(offer)
	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		return empty, err
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(answer); err != nil {
		return empty, err
	}
	timer := time.NewTimer(8 * time.Second)
	defer timer.Stop()
	select {
	case <-gathered:
		return *pc.LocalDescription(), nil
	case <-timer.C:
		return empty, errors.New("ICE gathering timed out")
	case <-parent.Done():
		return empty, parent.Err()
	case <-s.ctx.Done():
		return empty, s.ctx.Err()
	}
}

func (s *session) handleChannel(channel *webrtc.DataChannel) {
	if !s.acceptChannel(channel) {
		_ = channel.Close()
		return
	}
	clipboard, _ := s.host.input.(clipboardDevice)
	_, hasFileClipboard := s.host.input.(fileClipboardDevice)
	switch channel.Label() {
	case "control":
		channel.OnOpen(func() {
			capabilities := struct {
				Type            string `json:"type"`
				Clipboard       bool   `json:"clipboard"`
				ClipboardFiles  bool   `json:"clipboardFiles"`
				PositionedWheel bool   `json:"positionedWheel"`
				Files           bool   `json:"files"`
				FileReceive     bool   `json:"fileReceive"`
				Audio           bool   `json:"audio"`
			}{"capabilities", clipboard != nil && clipboard.ClipboardAvailable(), s.host.options.approvals && hasFileClipboard, true, s.host.options.approvals, s.host.options.approvals, s.audioTrack != nil}
			payload, _ := json.Marshal(capabilities)
			_ = channel.SendText(string(payload))
			select {
			case s.control <- channel:
			default:
			}
		})
		channel.OnClose(s.cancel)
	}
	channel.OnMessage(func(message webrtc.DataChannelMessage) {
		if !message.IsString {
			return
		}
		pointer := channel.Label() == "pointer"
		if !pointer {
			var header controlMessage
			if json.Unmarshal(message.Data, &header) != nil ||
				s.handleClipboard(channel, clipboard, header, message.Data) || s.handleAudio(channel, header.Type, len(message.Data)) {
				return
			}
		}
		if len(message.Data) > 1024 {
			return
		}
		var event positionedEvent
		if err := json.Unmarshal(message.Data, &event); err != nil || (pointer && event.Type != "move") {
			return
		}
		s.handleInput(event, pointer)
	})
}

type controlMessage struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

func drainRTCP(sender *webrtc.RTPSender) {
	buffer := make([]byte, 1500)
	for {
		if _, _, err := sender.Read(buffer); err != nil {
			return
		}
	}
}

func (s *session) acceptChannel(channel *webrtc.DataChannel) bool {
	s.channelMu.Lock()
	defer s.channelMu.Unlock()
	switch channel.Label() {
	case "control":
		if s.controlSeen || !channel.Ordered() || channel.MaxPacketLifeTime() != nil || channel.MaxRetransmits() != nil {
			return false
		}
		s.controlSeen = true
	case "pointer":
		if s.pointerSeen {
			return false
		}
		s.pointerSeen = true
	default:
		return false
	}
	return true
}

type positionedEvent struct {
	input.Event
	Seq          uint64   `json:"seq"`
	AfterControl uint64   `json:"afterControl"`
	X            *float64 `json:"x"`
	Y            *float64 `json:"y"`
}

func (s *session) handleInput(event positionedEvent, pointer bool) {
	if pointer {
		// Hover is transient. Discard packets while a clipboard operation or a
		// positioned control is applying, so delayed cursor moves cannot queue.
		if !s.eventMu.TryLock() {
			return
		}
	} else {
		s.eventMu.Lock()
	}
	defer s.eventMu.Unlock()
	if s.ctx.Err() != nil {
		return
	}
	if event.X != nil {
		event.Event.X = *event.X
	}
	if event.Y != nil {
		event.Event.Y = *event.Y
	}
	if pointer && event.AfterControl > s.lastControl {
		if event.Seq > s.lastMotion && (s.pendingMove == nil || event.Seq > s.pendingMove.Seq) {
			s.pendingMove = &event
		}
		return
	}
	s.applyPositioned(event)
	if pointer {
		return
	}
	switch event.Type {
	case "move", "button", "wheel":
		if event.Seq > s.lastControl {
			s.lastControl = event.Seq
		}
	case "release":
		s.pendingMove = nil
	}
	if pending := s.pendingMove; pending != nil && pending.AfterControl <= s.lastControl {
		s.pendingMove = nil
		s.applyPositioned(*pending)
	}
}

func (s *session) applyPositioned(event positionedEvent) {
	if event.Type == "move" && event.Seq != 0 && event.Seq <= s.lastMotion {
		return
	}
	if (event.Type == "move" || event.Type == "button" || event.Type == "wheel") && event.Seq > s.lastMotion {
		s.lastMotion = event.Seq
	}
	var err error
	if event.Type == "wheel" && event.X != nil && event.Y != nil {
		err = s.host.input.Apply(input.Event{Type: "move", X: event.Event.X, Y: event.Event.Y})
	}
	if err == nil {
		err = s.host.input.Apply(event.Event)
	}
	if err != nil && !s.inputError {
		s.host.logger.Printf("键鼠输入失败: %v", err)
		s.inputError = true
	}
}

func (s *session) run(config capture.Config) {
	defer s.close()
	timer := time.NewTimer(15 * time.Second)
	select {
	case <-s.connected:
		timer.Stop()
	case <-s.ctx.Done():
		timer.Stop()
		return
	case <-timer.C:
		s.problem = "画面连接超时。请确认两台设备在同一局域网，并允许 LanRemote 通过专用网络防火墙。"
		s.host.logger.Print(s.problem)
		return
	}
	if s.ctx.Err() != nil {
		return
	}
	if s.host.options.onSession != nil {
		s.host.options.onSession(true, "")
	}
	s.host.logger.Printf("远控已连接，画质上限 %d×%d %d fps，码率 %d kbps", config.Width, config.Height, config.FPS, config.BitrateKbps)
	lastLog := time.Now()
	var winPkts, winBytes, winFrames uint64
	err := s.host.capture(s.ctx, config, func(packet []byte) error {
		winPkts++
		winBytes += uint64(len(packet))
		if len(packet) >= 2 && packet[1]&0x80 != 0 {
			winFrames++
		}
		if now := time.Now(); now.Sub(lastLog) >= 3*time.Second {
			dt := now.Sub(lastLog).Seconds()
			s.host.logger.Printf("[video-tx] fps=%.1f pkts/s=%.0f kbps=%.0f", float64(winFrames)/dt, float64(winPkts)/dt, float64(winBytes*8)/dt/1000)
			lastLog = now
			winPkts, winBytes, winFrames = 0, 0, 0
		}
		_, err := s.track.Write(packet)
		return err
	})
	if err != nil && s.ctx.Err() == nil {
		s.problem = "无法采集画面。请解锁被控设备，检查 FFmpeg 及系统屏幕录制权限，再重新连接。"
		s.host.logger.Printf("画面采集失败: %v", err)
		s.sendCaptureError()
	}
}

func (s *session) sendCaptureError() {
	deadline := time.NewTimer(time.Second)
	defer deadline.Stop()
	select {
	case channel := <-s.control:
		payload, _ := json.Marshal(map[string]string{"type": "error", "message": s.problem})
		if channel.SendText(string(payload)) == nil {
			select {
			case <-s.ctx.Done():
			case <-deadline.C:
			}
		}
	case <-s.ctx.Done():
	case <-deadline.C:
	}
}

func (s *session) close() {
	s.cancel()
	s.stopAudio()
	s.eventMu.Lock()
	s.host.input.ReleaseAll()
	s.eventMu.Unlock()
	if s.pc != nil {
		_ = s.pc.Close()
	}
	// Cancellation interrupts an active upload's body read. Join its cleanup
	// before reporting the session closed or accepting another controller.
	s.uploadMu.Lock()
	s.uploadMu.Unlock()
	s.host.mu.Lock()
	if s.host.options.onSession != nil {
		s.host.options.onSession(false, s.problem)
	}
	close(s.done)
	s.host.active = nil
	s.host.mu.Unlock()
}

package host

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/rtcp"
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
	lastMotion    uint64
	lastControl   uint64
	pendingMove   *positionedEvent
	inputError    bool
	problem       string
	token         string
	source        netip.Addr
	rtcpStats     videoRTCPStats
	lastTelemetry atomic.Int64
}

type videoRTCPStats struct {
	nack     atomic.Uint64
	pli      atomic.Uint64
	fir      atomic.Uint64
	rrLost   atomic.Uint32
	rrFrac   atomic.Uint32
	rrJitter atomic.Uint32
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
	go s.monitorVideoRTCP(sender)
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
		local := *pc.LocalDescription()
		s.logNegotiatedVideo(local)
		return local, nil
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
				s.handleClipboard(channel, clipboard, header, message.Data) ||
				s.handleAudio(channel, header.Type, len(message.Data)) ||
				s.handleTelemetry(header.Type, message.Data) {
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

func (s *session) monitorVideoRTCP(sender *webrtc.RTPSender) {
	for {
		pkts, _, err := sender.ReadRTCP()
		if err != nil {
			return
		}
		for _, pkt := range pkts {
			switch p := pkt.(type) {
			case *rtcp.TransportLayerNack:
				s.rtcpStats.nack.Add(1)
			case *rtcp.PictureLossIndication:
				s.rtcpStats.pli.Add(1)
			case *rtcp.FullIntraRequest:
				s.rtcpStats.fir.Add(1)
			case *rtcp.ReceiverReport:
				for _, r := range p.Reports {
					s.rtcpStats.rrLost.Store(r.TotalLost)
					s.rtcpStats.rrFrac.Store(uint32(r.FractionLost))
					s.rtcpStats.rrJitter.Store(r.Jitter)
				}
			}
		}
	}
}

func (s *session) logNegotiatedVideo(desc webrtc.SessionDescription) {
	if s.host.logger == nil {
		return
	}
	parsed, err := desc.Unmarshal()
	if err != nil {
		return
	}
	for _, m := range parsed.MediaDescriptions {
		if m.MediaName.Media != "video" {
			continue
		}
		var h264, rtx, fb []string
		for _, attr := range m.Attributes {
			switch attr.Key {
			case "rtpmap":
				low := strings.ToLower(attr.Value)
				if strings.Contains(low, "h264") {
					h264 = append(h264, attr.Value)
				} else if strings.Contains(low, "rtx") {
					rtx = append(rtx, attr.Value)
				}
			case "rtcp-fb":
				if len(fb) < 6 {
					fb = append(fb, attr.Value)
				}
			}
		}
		s.host.logger.Printf("[video-sdp] from=%s h264=%d rtx=%d fb=[%s]", s.source, len(h264), len(rtx), strings.Join(fb, ","))
		return
	}
}

func (s *session) handleTelemetry(msgType string, data []byte) bool {
	if msgType != "telemetry" {
		return false
	}
	if len(data) > 2048 {
		return true
	}
	now := time.Now().UnixNano()
	prev := s.lastTelemetry.Load()
	if now-prev < int64(time.Second) || !s.lastTelemetry.CompareAndSwap(prev, now) {
		return true
	}
	var t struct {
		Res      string  `json:"res"`
		FPS      int     `json:"fps"`
		RxPkts   uint64  `json:"rxPkts"`
		Lost     int64   `json:"lost"`
		RTX      uint64  `json:"rtx"`
		Decoded  uint64  `json:"decoded"`
		KF       uint64  `json:"kf"`
		Dropped  uint64  `json:"dropped"`
		Freezes  uint64  `json:"freezes"`
		RTTMs    int     `json:"rttMs"`
		Mbps     float64 `json:"mbps"`
		Nack     uint64  `json:"nack"`
		PLI      uint64  `json:"pli"`
		Dec      string  `json:"dec"`
		RS       int     `json:"rs"`
		Paused   bool    `json:"paused"`
		Hidden   bool    `json:"hidden"`
		Proto    string  `json:"proto"`
		PlayErr  string  `json:"playErr"`
	}
	if json.Unmarshal(data, &t) != nil {
		return true
	}
	if s.host.logger != nil {
		s.host.logger.Printf(
			"[viewer-rx] proto=%s res=%s fps=%d rxPkts=%d lost=%d rtx=%d dec=%d kf=%d drop=%d freeze=%d rtt=%dms mbps=%.1f nack=%d pli=%d impl=%q rs=%d paused=%v hidden=%v err=%q",
			t.Proto, t.Res, t.FPS, t.RxPkts, t.Lost, t.RTX, t.Decoded, t.KF, t.Dropped, t.Freezes,
			t.RTTMs, t.Mbps, t.Nack, t.PLI, t.Dec, t.RS, t.Paused, t.Hidden, t.PlayErr,
		)
	}
	return true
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
	s.host.logger.Printf("远控已连接，来源 %s，画质上限 %d×%d %d fps，码率 %d kbps", s.source, config.Width, config.Height, config.FPS, config.BitrateKbps)
	pacer := newBurstPacer()
	defer pacer.close()
	lastLog := time.Now()
	var winPkts, winBytes, winFrames, winGaps uint64
	var prevNack, prevPLI, prevFIR uint64
	var haveSeq bool
	var lastSeq uint16
	err := s.host.capture(s.ctx, config, func(packet []byte) error {
		winPkts++
		winBytes += uint64(len(packet))
		marker := len(packet) >= 2 && packet[1]&0x80 != 0
		if marker {
			winFrames++
		}
		if len(packet) >= 4 {
			seq := binary.BigEndian.Uint16(packet[2:4])
			if haveSeq && seq != lastSeq+1 {
				diff := uint16(seq - lastSeq - 1)
				if diff > 0 && diff < 1000 {
					winGaps += uint64(diff)
				}
			}
			lastSeq = seq
			haveSeq = true
		}
		if err := pacer.pace(s.ctx, marker); err != nil {
			return err
		}
		if now := time.Now(); now.Sub(lastLog) >= 3*time.Second {
			dt := now.Sub(lastLog).Seconds()
			curNack := s.rtcpStats.nack.Load()
			curPLI := s.rtcpStats.pli.Load()
			curFIR := s.rtcpStats.fir.Load()
			rrLost := s.rtcpStats.rrLost.Load()
			rrFrac := float64(s.rtcpStats.rrFrac.Load()) * 100.0 / 256.0
			rrJitter := s.rtcpStats.rrJitter.Load()
			s.host.logger.Printf(
				"[video-tx] fps=%.1f pkts/s=%.0f kbps=%.0f gaps=%d rtcp(nack=%d pli=%d fir=%d rrLost=%d frac=%.1f%% jitter=%d)",
				float64(winFrames)/dt, float64(winPkts)/dt, float64(winBytes*8)/dt/1000, winGaps,
				curNack-prevNack, curPLI-prevPLI, curFIR-prevFIR, rrLost, rrFrac, rrJitter,
			)
			lastLog = now
			winPkts, winBytes, winFrames, winGaps = 0, 0, 0, 0
			prevNack, prevPLI, prevFIR = curNack, curPLI, curFIR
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

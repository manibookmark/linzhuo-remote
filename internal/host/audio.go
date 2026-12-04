package host

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

type audioCaptureFunc func(context.Context, string, func([]byte) error) error

type sessionAudio struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func (s *session) negotiateAudio(offer webrtc.SessionDescription) {
	if s.host.audio == nil || !offersOpus(offer) {
		return
	}
	codec := webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2,
		SDPFmtpLine: "minptime=10;useinbandfec=1"}
	track, err := webrtc.NewTrackLocalStaticRTP(codec, "system-audio", "lanremote")
	if err != nil {
		return
	}
	sender, err := s.pc.AddTrack(track)
	if err != nil {
		return
	}
	s.audioTrack = track
	go drainRTCP(sender)
}

func offersOpus(offer webrtc.SessionDescription) bool {
	description, err := offer.Unmarshal()
	if err != nil {
		return false
	}
	for _, media := range description.MediaDescriptions {
		if media.MediaName.Media != "audio" || media.MediaName.Port.Value == 0 {
			continue
		}
		if _, onlySends := media.Attribute("sendonly"); onlySends {
			continue
		}
		if _, inactive := media.Attribute("inactive"); inactive {
			continue
		}
		for _, attr := range media.Attributes {
			if attr.Key == "rtpmap" {
				fields := strings.Fields(attr.Value)
				if len(fields) == 2 && strings.EqualFold(fields[1], "opus/48000/2") {
					return true
				}
			}
		}
	}
	return false
}

func (s *session) handleAudio(channel *webrtc.DataChannel, action string, length int) bool {
	if action != "audio-start" && action != "audio-stop" {
		return false
	}
	if length > 1024 || s.ctx.Err() != nil {
		return true
	}
	if action == "audio-stop" {
		s.stopAudio()
	} else if s.audioTrack == nil {
		sendAudioError(channel, "当前远控会话不支持系统声音。")
	} else {
		s.startAudio(channel)
	}
	return true
}

func (s *session) startAudio(channel *webrtc.DataChannel) {
	s.audioMu.Lock()
	defer s.audioMu.Unlock()
	if s.audioRun != nil || s.ctx.Err() != nil {
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	run := &sessionAudio{cancel: cancel, done: make(chan struct{})}
	s.audioRun = run
	go func() {
		defer cancel()
		clock := audioSourceClock{}
		_ = s.host.audio(ctx, s.host.options.FFmpeg, func(packet []byte) error {
			var audio rtp.Packet
			if err := audio.Unmarshal(packet); err != nil {
				return err
			}
			s.audioClock.retime(&clock, &audio, time.Now())
			return s.audioTrack.WriteRTP(&audio)
		})
		if ctx.Err() == nil {
			sendAudioError(channel, "系统声音采集已停止。请检查被控设备的播放设备后重试。")
		}
		s.audioMu.Lock()
		s.audioRun = nil
		close(run.done)
		s.audioMu.Unlock()
	}()
}

type audioRTPClock struct {
	sequence  uint16
	timestamp uint32
	last      time.Time
}

type audioSourceClock struct {
	initialized     bool
	sequenceOffset  uint16
	timestampOffset uint32
}

// FFmpeg chooses a new random RTP clock on each unmute. Continue the existing
// WebRTC track's clock across those restarts so the receiver can resume immediately.
func (c *audioRTPClock) retime(source *audioSourceClock, packet *rtp.Packet, now time.Time) {
	if !source.initialized {
		source.initialized = true
		if !c.last.IsZero() {
			const frameTicks = 960 // Opus 20 ms at 48 kHz.
			elapsedTicks := max(frameTicks, now.Sub(c.last).Milliseconds()*48)
			source.sequenceOffset = c.sequence + 1 - packet.SequenceNumber
			source.timestampOffset = c.timestamp + uint32(elapsedTicks) - packet.Timestamp
		}
	}
	packet.SequenceNumber += source.sequenceOffset
	packet.Timestamp += source.timestampOffset
	c.sequence, c.timestamp, c.last = packet.SequenceNumber, packet.Timestamp, now
}

func (s *session) stopAudio() {
	s.audioMu.Lock()
	run := s.audioRun
	if run != nil {
		run.cancel()
	}
	s.audioMu.Unlock()
	if run != nil {
		<-run.done
	}
}

func sendAudioError(channel *webrtc.DataChannel, message string) {
	payload, _ := json.Marshal(struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	}{"audio-error", message})
	_ = channel.SendText(string(payload))
}

package host

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/pion/webrtc/v4"

	"lanremote/internal/capture"
)

type micSink interface {
	WriteRTP([]byte) error
	Close()
}

type micStartFunc func(context.Context, string) (micSink, error)

func defaultMicStart(ctx context.Context, ffmpeg string) (micSink, error) {
	return capture.StartMicSink(ctx, ffmpeg)
}

func (h *host) micInfo() (available bool, deviceName string) {
	if h.options.mic != nil {
		return true, "Virtual Microphone"
	}
	info, ok := capture.FindVirtualMic()
	if !ok {
		return false, ""
	}
	return true, info.Name
}

func (h *host) startMicSink(ctx context.Context) (micSink, error) {
	if h.options.mic != nil {
		return h.options.mic(ctx, h.options.FFmpeg)
	}
	return defaultMicStart(ctx, h.options.FFmpeg)
}

func (s *session) handleRemoteTrack(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
	if track.Kind() != webrtc.RTPCodecTypeAudio {
		return
	}
	if s.host.logger != nil {
		s.host.logger.Printf("[mic] 收到主控端语音轨道 codec=%s pt=%d", track.Codec().MimeType, track.PayloadType())
	}
	buf := make([]byte, 1500)
	for {
		n, _, err := track.Read(buf)
		if err != nil {
			return
		}
		s.micSinkMu.RLock()
		sink := s.micSink
		if sink != nil {
			if err := sink.WriteRTP(buf[:n]); err == nil {
				if s.micPkts.Add(1) == 1 && s.host.logger != nil {
					s.host.logger.Printf("[mic] 已转发首个主控端语音包 (%d bytes)", n)
				}
			}
		}
		s.micSinkMu.RUnlock()
	}
}

func (s *session) handleMic(channel *webrtc.DataChannel, action string, length int) bool {
	if action != "mic-start" && action != "mic-stop" {
		return false
	}
	if length > 1024 || s.ctx.Err() != nil {
		return true
	}
	want := action == "mic-start"
	s.micWantMu.Lock()
	s.micWant = want
	s.micChannel = channel
	s.micWantMu.Unlock()
	go s.reconcileMic()
	return true
}

func (s *session) reconcileMic() {
	s.micOpMu.Lock()
	defer s.micOpMu.Unlock()
	for {
		s.micWantMu.Lock()
		want := s.micWant && s.ctx.Err() == nil
		ch := s.micChannel
		s.micWantMu.Unlock()

		s.micSinkMu.RLock()
		have := s.micSink != nil
		s.micSinkMu.RUnlock()

		if want == have {
			return
		}
		if !want {
			s.micSinkMu.Lock()
			sink := s.micSink
			s.micSink = nil
			s.micSinkMu.Unlock()
			if sink != nil {
				sink.Close()
				if s.host.logger != nil {
					s.host.logger.Printf("[mic] 已停止远端语音输入（共转发 %d 个音频包）", s.micPkts.Load())
				}
			}
			continue
		}

		sink, err := s.host.startMicSink(s.ctx)
		if err != nil {
			s.micWantMu.Lock()
			s.micWant = false
			s.micWantMu.Unlock()
			if s.ctx.Err() == nil {
				if s.host.logger != nil {
					s.host.logger.Printf("[mic] 启动远端语音输入失败: %v", err)
				}
				if ch != nil {
					sendMicError(ch, "远端语音输入暂不可用："+strings.TrimSpace(err.Error()))
				}
			}
			return
		}

		s.micWantMu.Lock()
		stillWant := s.micWant && s.ctx.Err() == nil
		s.micWantMu.Unlock()
		if !stillWant {
			sink.Close()
			continue
		}
		s.micPkts.Store(0)
		s.micSinkMu.Lock()
		s.micSink = sink
		s.micSinkMu.Unlock()
		if s.host.logger != nil {
			s.host.logger.Printf("[mic] 已开启远端语音输入")
		}
	}
}

func (s *session) stopMic() {
	s.micWantMu.Lock()
	s.micWant = false
	s.micWantMu.Unlock()
	s.reconcileMic()
}

func sendMicError(channel *webrtc.DataChannel, message string) {
	payload, _ := json.Marshal(struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	}{"mic-error", message})
	_ = channel.SendText(string(payload))
}

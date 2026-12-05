package host

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/pion/webrtc/v4"

	"lanremote/internal/capture"
)

type micSink interface {
	WriteRTP([]byte) error
	Done() <-chan struct{}
	Close()
}

// micStartFunc opens the host's virtual microphone. onFeedback is invoked once
// if the sink detects sustained howling from a feedback loop.
type micStartFunc func(ctx context.Context, ffmpeg string, onFeedback func()) (micSink, error)

const micFeedbackMessage = "检测到啸叫回声，已自动关闭麦克风语音输入。两台电脑离得很近时，请给主控电脑戴耳机，或调低主控电脑的扬声器音量后再开启。"

func defaultMicStart(ctx context.Context, ffmpeg string, onFeedback func()) (micSink, error) {
	return capture.StartMicSink(ctx, ffmpeg, onFeedback)
}

// micInfo reports whether remote voice input can be used, the detected driver
// name, and (when unusable) the reason shown to the controller.
func (h *host) micInfo() (available bool, deviceName, problem string) {
	if h.options.mic != nil {
		return true, "Virtual Microphone", ""
	}
	name, problem := capture.MicStatus()
	return name != "" && problem == "", name, problem
}

func (h *host) startMicSink(ctx context.Context, onFeedback func()) (micSink, error) {
	if h.options.mic != nil {
		return h.options.mic(ctx, h.options.FFmpeg, onFeedback)
	}
	return defaultMicStart(ctx, h.options.FFmpeg, onFeedback)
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
	if want {
		s.micQuickExits = 0
	}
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

		sink, err := s.host.startMicSink(s.ctx, s.micFeedback)
		if err != nil {
			s.micWantMu.Lock()
			s.micWant = false
			s.micWantMu.Unlock()
			if s.ctx.Err() == nil {
				if s.host.logger != nil {
					s.host.logger.Printf("[mic] 启动远端语音输入失败: %v", err)
				}
				if ch != nil {
					sendMicError(ch, "", "远端语音输入暂不可用："+strings.TrimSpace(err.Error()))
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
		if sink.Done() != nil {
			go s.watchMicSink(sink)
		}
	}
}

// watchMicSink automatically restarts virtual microphone forwarding if the
// underlying WASAPI render client or Opus decoder exits unexpectedly mid-session.
func (s *session) watchMicSink(sink micSink) {
	started := time.Now()
	select {
	case <-s.ctx.Done():
		return
	case <-sink.Done():
	}
	s.micSinkMu.Lock()
	stillCurrent := s.micSink == sink
	if stillCurrent {
		s.micSink = nil
	}
	s.micSinkMu.Unlock()
	if !stillCurrent || s.ctx.Err() != nil {
		return
	}
	s.micWantMu.Lock()
	want := s.micWant
	ch := s.micChannel
	if time.Since(started) >= 2*time.Second {
		s.micQuickExits = 0
	} else {
		s.micQuickExits++
	}
	tooMany := s.micQuickExits >= 5
	if tooMany {
		s.micWant = false
	}
	s.micWantMu.Unlock()
	if !want {
		return
	}
	if tooMany {
		if s.host.logger != nil {
			s.host.logger.Printf("[mic] 远端语音输入连续异常中断，已停止自动重试")
		}
		if ch != nil && s.ctx.Err() == nil {
			sendMicError(ch, "", "远端语音输入异常中断，请按 Ctrl+Alt+M 重新开启。")
		}
		return
	}
	if s.host.logger != nil {
		s.host.logger.Printf("[mic] 远端语音输入意外中断，正在自动恢复")
	}
	select {
	case <-s.ctx.Done():
		return
	case <-time.After(300 * time.Millisecond):
	}
	s.reconcileMic()
}

// micFeedback stops voice input after the sink detects a howling loop and
// tells the controller to switch its microphone off.
func (s *session) micFeedback() {
	s.micWantMu.Lock()
	s.micWant = false
	ch := s.micChannel
	s.micWantMu.Unlock()
	if s.host.logger != nil {
		s.host.logger.Printf("[mic] 检测到啸叫回声，已自动关闭远端语音输入")
	}
	s.reconcileMic()
	if ch != nil && s.ctx.Err() == nil {
		sendMicError(ch, "feedback", micFeedbackMessage)
	}
}

func (s *session) stopMic() {
	s.micWantMu.Lock()
	s.micWant = false
	s.micWantMu.Unlock()
	s.reconcileMic()
}

// prepareAudioRouting routes host sound like dedicated remote desktop tools:
// host speakers go silent locally, system sound streams to the controller, and
// the virtual cable carries only the controller's voice.
func (s *session) prepareAudioRouting() {
	s.routingMu.Lock()
	defer s.routingMu.Unlock()
	if s.routingDone || s.host.routeAudio == nil || s.ctx.Err() != nil {
		return
	}
	s.routingDone = true
	s.unroute = s.host.routeAudio()
}

func (s *session) restoreAudioRouting() {
	s.routingMu.Lock()
	defer s.routingMu.Unlock()
	s.routingDone = true
	if s.unroute != nil {
		s.unroute()
		s.unroute = nil
	}
}

func sendMicError(channel *webrtc.DataChannel, reason, message string) {
	payload, _ := json.Marshal(struct {
		Type    string `json:"type"`
		Reason  string `json:"reason,omitempty"`
		Message string `json:"message"`
	}{"mic-error", reason, message})
	_ = channel.SendText(string(payload))
}

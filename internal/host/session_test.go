package host

import (
	"bytes"
	"context"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/pion/rtp"

	"lanremote/internal/capture"
	"lanremote/internal/input"
	"lanremote/internal/netinfo"
)

func TestPositionedInputWaitsForReliableControl(t *testing.T) {
	device := &testInput{events: make(chan input.Event, 8)}
	s := &session{host: &host{input: device}, ctx: context.Background()}
	readEvent := func() input.Event {
		t.Helper()
		select {
		case event := <-device.events:
			return event
		default:
			t.Fatal("expected an input event")
			return input.Event{}
		}
	}
	x, y := .3, .8
	s.handleInput(positionedEvent{Event: input.Event{Type: "move"}, Seq: 3, AfterControl: 2, X: &x, Y: &y}, true)
	select {
	case <-device.events:
		t.Fatal("hover passed the button event it depended on")
	default:
	}
	xButton := .1
	s.handleInput(positionedEvent{Event: input.Event{Type: "button", Down: true}, Seq: 2, X: &xButton, Y: &y}, false)
	button, hover := readEvent(), readEvent()
	if button.Type != "button" || button.X != xButton || hover.Type != "move" || hover.X != x {
		t.Fatalf("unexpected button and hover order: %+v / %+v", button, hover)
	}
	s.handleInput(positionedEvent{Event: input.Event{Type: "move"}, Seq: 1}, true)
	select {
	case <-device.events:
		t.Fatal("stale hover was applied after the button")
	default:
	}
	s.handleInput(positionedEvent{Event: input.Event{Type: "wheel", DeltaY: 1}, Seq: 4, X: &xButton, Y: &y}, false)
	position, wheel := readEvent(), readEvent()
	if position.Type != "move" || position.X != xButton || position.Y != y || wheel.Type != "wheel" || wheel.DeltaY != 1 {
		t.Fatalf("wheel position and scroll did not apply together: %+v / %+v", position, wheel)
	}
}

func TestAudioClockSurvivesAnEncoderRestart(t *testing.T) {
	var clock audioRTPClock
	var source audioSourceClock
	now := time.Now()
	packet := rtp.Packet{Header: rtp.Header{SequenceNumber: 65535, Timestamp: 70000}}
	clock.retime(&source, &packet, now)
	restarted := audioSourceClock{}
	packet.SequenceNumber, packet.Timestamp = 600, 5000
	clock.retime(&restarted, &packet, now.Add(time.Second))
	if packet.SequenceNumber != 0 || packet.Timestamp != 118000 {
		t.Fatalf("stream restarted at sequence %d and timestamp %d", packet.SequenceNumber, packet.Timestamp)
	}
	packet.SequenceNumber, packet.Timestamp = 601, 5960
	clock.retime(&restarted, &packet, now.Add(time.Second+20*time.Millisecond))
	if packet.SequenceNumber != 1 || packet.Timestamp != 118960 {
		t.Fatalf("clock did not preserve the next packet: %+v", packet.Header)
	}
}

func TestBurstPacerPassesSmallFramesAndPacesLargeBursts(t *testing.T) {
	p := newBurstPacer(false)
	defer p.close()
	ctx := context.Background()

	// Small P-frame (<= freeBurst packets) should pass with negligible delay.
	start := time.Now()
	for i := range 10 {
		if err := p.pace(ctx, i == 9); err != nil {
			t.Fatal(err)
		}
	}
	if elapsed := time.Since(start); elapsed > 5*time.Millisecond {
		t.Fatalf("small P-frame unexpectedly delayed by %v", elapsed)
	}

	// Large IDR burst (36 packets) should pace across multiple chunks.
	start = time.Now()
	for i := range 36 {
		if err := p.pace(ctx, i == 35); err != nil {
			t.Fatal(err)
		}
	}
	if elapsed := time.Since(start); elapsed < 2*time.Millisecond {
		t.Fatalf("large IDR burst was not paced (elapsed=%v)", elapsed)
	}
}

func TestSessionLogsViewerTelemetry(t *testing.T) {
	var buf bytes.Buffer
	s := &session{host: &host{logger: log.New(&buf, "", 0)}, ctx: context.Background()}
	payload := []byte(`{"type":"telemetry","proto":"UDP","res":"1920x1080","fps":60,"rxPkts":1200,"lost":2,"rtx":2,"decoded":120,"kf":2,"rttMs":7,"mbps":4.2}`)
	if !s.handleTelemetry("telemetry", payload) {
		t.Fatal("telemetry message was not handled")
	}
	if !strings.Contains(buf.String(), "[viewer-rx]") || !strings.Contains(buf.String(), "rtx=2") {
		t.Fatalf("expected telemetry log entry, got %q", buf.String())
	}
}

func TestChooseAutoProfile(t *testing.T) {
	// RTX 2K laptop over Wi-Fi: picks native 2560x1440@60 (triggers zero-copy NVENC).
	got := chooseAutoProfile(netinfo.WiFi, netinfo.Wired, 2560, 1440, "nvidia")
	if got.Width != 2560 || got.Height != 1440 || got.FPS != 60 || got.BitrateKbps != 10000 || got.H264Level != 52 {
		t.Fatalf("nvidia 2K wifi = %+v", got)
	}
	// 4K monitor on gigabit wired LAN: native 4K60.
	got = chooseAutoProfile(netinfo.Wired, netinfo.Wired, 3840, 2160, "nvidia")
	if got.Width != 3840 || got.Height != 2160 || got.FPS != 60 || got.BitrateKbps != 16000 || got.H264Level != 52 {
		t.Fatalf("nvidia 4K wired = %+v", got)
	}
	// 4K monitor when viewer is on Wi-Fi: cap to 1080p60 so Wi-Fi stays smooth.
	got = chooseAutoProfile(netinfo.Wired, netinfo.WiFi, 3840, 2160, "nvidia")
	if got.Width != 1920 || got.Height != 1080 || got.FPS != 60 || got.BitrateKbps != 8000 || got.H264Level != 42 {
		t.Fatalf("nvidia 4K wifi = %+v", got)
	}
	// Software-only GPU over Wi-Fi: lightweight 720p30.
	got = chooseAutoProfile(netinfo.WiFi, netinfo.WiFi, 1920, 1080, "software")
	if got.Width != 1280 || got.Height != 720 || got.FPS != 30 || got.BitrateKbps != 3000 {
		t.Fatalf("software wifi = %+v", got)
	}
	// Log live display/GPU probe on the local host.
	w, h, gpu := capture.PrimaryDisplayInfo()
	t.Logf("PrimaryDisplayInfo: %dx%d gpu=%q", w, h, gpu)
}

package host

import (
	"context"
	"testing"
	"time"

	"github.com/pion/rtp"

	"lanremote/internal/input"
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

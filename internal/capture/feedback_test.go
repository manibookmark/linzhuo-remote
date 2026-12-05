package capture

import (
	"encoding/binary"
	"math"
	"testing"
)

func f32Tone(amplitude float64, samples int) []byte {
	buf := make([]byte, samples*4)
	for i := range samples {
		v := float32(amplitude * math.Sin(float64(i)*0.3))
		binary.LittleEndian.PutUint32(buf[i*4:], math.Float32bits(v))
	}
	return buf
}

func TestPCMRMSFormats(t *testing.T) {
	if got := pcmRMS(f32Tone(1, 4800), "f32le"); math.Abs(got-0.707) > 0.02 {
		t.Fatalf("f32 full-scale sine RMS = %.3f", got)
	}
	s16 := make([]byte, 4)
	neg, pos := int16(-16384), int16(16384)
	binary.LittleEndian.PutUint16(s16, uint16(neg))
	binary.LittleEndian.PutUint16(s16[2:], uint16(pos))
	if got := pcmRMS(s16, "s16le"); math.Abs(got-0.5) > 0.001 {
		t.Fatalf("s16 RMS = %.3f", got)
	}
	if got := pcmRMS([]byte{0, 0, 0xc0}, "s24le"); math.Abs(got-0.5) > 0.001 {
		t.Fatalf("s24 negative RMS = %.3f", got)
	}
}

func TestFeedbackDetectorIgnoresSpeechAndCatchesHowl(t *testing.T) {
	d := newFeedbackDetector(150, 120, -8)
	speechLoud := pcmRMS(f32Tone(0.9, 480), "f32le")
	quiet := pcmRMS(f32Tone(0.05, 480), "f32le")
	// Speech: short loud syllables separated by pauses, for 10 seconds.
	for i := range 1000 {
		level := quiet
		if i%25 < 8 {
			level = speechLoud
		}
		if d.observe(level) {
			t.Fatalf("speech-like signal flagged as feedback at chunk %d", i)
		}
	}
	// Howl: continuous near-full-scale tone.
	triggered := -1
	for i := range 300 {
		if d.observe(speechLoud) {
			triggered = i
			break
		}
	}
	if triggered < 0 || triggered > 160 {
		t.Fatalf("sustained howl was not caught quickly (chunk %d)", triggered)
	}
}

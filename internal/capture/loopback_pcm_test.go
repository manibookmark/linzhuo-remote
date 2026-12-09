package capture

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"testing"
)

func TestLoopbackWaveFormat(t *testing.T) {
	for _, tc := range []struct {
		format                  string
		channels, rate, outBits int
	}{
		{"f32le", 2, 48000, 32},
		{"s16le", 1, 8000, 32},
		{"s24le", 6, 44100, 32},
		{"s32le", 2, 48000, 32},
		{"f64le", 8, 384000, 64},
	} {
		h := loopbackWaveHeader(tc.rate, tc.channels, tc.format)
		le := binary.LittleEndian
		if string(h[:4]) != "RIFF" || string(h[8:16]) != "WAVEfmt " || string(h[36:40]) != "data" ||
			le.Uint32(h[4:]) != math.MaxUint32 || le.Uint32(h[40:]) != math.MaxUint32 ||
			le.Uint32(h[16:]) != 16 || le.Uint16(h[20:]) != 3 ||
			int(le.Uint16(h[22:])) != tc.channels || int(le.Uint32(h[24:])) != tc.rate ||
			int(le.Uint16(h[34:])) != tc.outBits || int(le.Uint16(h[32:])) != tc.channels*tc.outBits/8 ||
			int(le.Uint32(h[28:])) != tc.rate*tc.channels*tc.outBits/8 {
			t.Errorf("%s header: %x", tc.format, h)
		}
	}
	if !isUnsupportedWavMaxSize(errors.New("Unrecognized option 'max_size'.")) ||
		!isUnsupportedWavMaxSize(errors.New("Option max_size not found.")) ||
		isUnsupportedWavMaxSize(errors.New("broken pipe")) {
		t.Error("unexpected max_size fallback detection")
	}
}

func TestLoopbackIntegerSamplesToFloat(t *testing.T) {
	for _, width := range []int{2, 3, 4} {
		var out bytes.Buffer
		w := &floatPCMWriter{dst: &out, sampleBytes: width}
		for _, value := range []int32{math.MinInt32, -1 << 30, 0, 1 << 30, math.MaxInt32} {
			var sample [4]byte
			binary.LittleEndian.PutUint32(sample[:], uint32(value))
			// PCM stores the signed sample little endian at its native bit depth.
			n, err := w.Write(sample[4-width:])
			if n != width || err != nil {
				t.Fatalf("%d-bit write = %d, %v", 8*width, n, err)
			}
			discardBits := (4 - width) * 8
			want := float32(value>>discardBits<<discardBits) / (1 << 31)
			got := math.Float32frombits(binary.LittleEndian.Uint32(out.Bytes()))
			if got != want {
				t.Errorf("%d-bit %d: got %v, want %v", 8*width, value, got, want)
			}
			out.Reset()
		}
	}
}

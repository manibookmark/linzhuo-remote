package capture

import (
	"encoding/binary"
	"io"
	"math"
	"strings"
)

func loopbackWaveFrameBytes(format string, channels int) int {
	if format == "f64le" {
		return channels * 8
	}
	return channels * 4
}

// A streaming WAV header lets FFmpeg read one Opus frame's worth of samples
// at a time. Its raw PCM demuxer groups 4096 samples at 48 kHz (~85 ms).
// IEEE float avoids the WAV demuxer's 64 KiB SPDIF probe on integer PCM.
func loopbackWaveHeader(rate, channels int, format string) []byte {
	h := make([]byte, 44)
	copy(h, "RIFF")
	binary.LittleEndian.PutUint32(h[4:], math.MaxUint32)
	copy(h[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(h[16:], 16)
	binary.LittleEndian.PutUint16(h[20:], 3) // WAVE_FORMAT_IEEE_FLOAT
	binary.LittleEndian.PutUint16(h[22:], uint16(channels))
	binary.LittleEndian.PutUint32(h[24:], uint32(rate))
	align := loopbackWaveFrameBytes(format, channels)
	binary.LittleEndian.PutUint32(h[28:], uint32(rate*align))
	binary.LittleEndian.PutUint16(h[32:], uint16(align))
	binary.LittleEndian.PutUint16(h[34:], uint16(8*align/channels))
	copy(h[36:], "data")
	binary.LittleEndian.PutUint32(h[40:], math.MaxUint32)
	return h
}

func isUnsupportedWavMaxSize(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "Unrecognized option 'max_size'") ||
		strings.Contains(msg, "Option max_size not found")
}

// WASAPI supplies complete interleaved samples. Float endpoints go straight
// to the pipe; integer endpoints use this writer at their native sample rate.
type floatPCMWriter struct {
	dst         io.Writer
	sampleBytes int
	buf         []byte
}

func (w *floatPCMWriter) Write(p []byte) (int, error) {
	if len(p)%w.sampleBytes != 0 {
		return 0, io.ErrUnexpectedEOF
	}
	size := len(p) / w.sampleBytes * 4
	if cap(w.buf) < size {
		w.buf = make([]byte, size)
	}
	out := w.buf[:size]
	for i, j := 0, 0; j < size; i, j = i+w.sampleBytes, j+4 {
		var sample int32
		switch w.sampleBytes {
		case 2:
			sample = int32(int16(binary.LittleEndian.Uint16(p[i:]))) << 16
		case 3:
			sample = int32(p[i])<<8 | int32(p[i+1])<<16 | int32(p[i+2])<<24
		case 4:
			sample = int32(binary.LittleEndian.Uint32(p[i:]))
		}
		binary.LittleEndian.PutUint32(out[j:], math.Float32bits(float32(sample)/(1<<31)))
	}
	n, err := w.dst.Write(out)
	if n < size && err == nil {
		err = io.ErrShortWrite
	}
	return n / 4 * w.sampleBytes, err
}

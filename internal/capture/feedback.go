package capture

import (
	"encoding/binary"
	"math"
)

// feedbackDetector recognises acoustic howling in the controller microphone
// stream. Normal speech rarely holds a loud RMS level for more than a few
// hundred milliseconds, while a feedback loop between two nearby computers
// saturates near full scale continuously.
type feedbackDetector struct {
	window    []bool
	idx       int
	hot       int
	threshold float64
	need      int
}

// newFeedbackDetector watches the last chunks observations and triggers when
// at least need of them exceed thresholdDB (dBFS RMS).
func newFeedbackDetector(chunks, need int, thresholdDB float64) *feedbackDetector {
	return &feedbackDetector{
		window:    make([]bool, chunks),
		threshold: math.Pow(10, thresholdDB/20),
		need:      need,
	}
}

func (d *feedbackDetector) observe(rms float64) bool {
	loud := rms >= d.threshold
	if d.window[d.idx] {
		d.hot--
	}
	d.window[d.idx] = loud
	if loud {
		d.hot++
	}
	d.idx = (d.idx + 1) % len(d.window)
	return d.hot >= d.need
}

// pcmRMS returns the linear RMS level (0..1) of interleaved little-endian PCM.
func pcmRMS(data []byte, format string) float64 {
	var sum float64
	var n int
	switch format {
	case "f32le":
		for i := 0; i+4 <= len(data); i += 4 {
			v := float64(math.Float32frombits(binary.LittleEndian.Uint32(data[i:])))
			sum += v * v
			n++
		}
	case "f64le":
		for i := 0; i+8 <= len(data); i += 8 {
			v := math.Float64frombits(binary.LittleEndian.Uint64(data[i:]))
			sum += v * v
			n++
		}
	case "s16le":
		for i := 0; i+2 <= len(data); i += 2 {
			v := float64(int16(binary.LittleEndian.Uint16(data[i:]))) / 32768
			sum += v * v
			n++
		}
	case "s24le":
		for i := 0; i+3 <= len(data); i += 3 {
			raw := int32(uint32(data[i]) | uint32(data[i+1])<<8 | uint32(data[i+2])<<16)
			raw = raw << 8 >> 8
			v := float64(raw) / 8388608
			sum += v * v
			n++
		}
	case "s32le":
		for i := 0; i+4 <= len(data); i += 4 {
			v := float64(int32(binary.LittleEndian.Uint32(data[i:]))) / 2147483648
			sum += v * v
			n++
		}
	}
	if n == 0 {
		return 0
	}
	return math.Sqrt(sum / float64(n))
}

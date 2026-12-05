package host

import (
	"encoding/binary"
	"fmt"
	"time"
)

// rtpRewriter keeps the outgoing RTP sequence numbers and timestamps
// continuous when FFmpeg restarts (bitrate changes, capture fallback, display
// changes). Each FFmpeg process picks a random SSRC, sequence and timestamp
// base; forwarding those jumps makes WebRTC receivers discard frames as stale
// or wait on a huge sequence gap, which shows up as a frozen picture.
type rtpRewriter struct {
	started  bool
	inSSRC   uint32
	seqOff   uint16
	tsOff    uint32
	lastSeq  uint16
	lastTS   uint32
	lastWall time.Time
	restarts int
}

func (r *rtpRewriter) rewrite(packet []byte, now time.Time) {
	if len(packet) < 12 {
		return
	}
	ssrc := binary.BigEndian.Uint32(packet[8:12])
	seq := binary.BigEndian.Uint16(packet[2:4])
	ts := binary.BigEndian.Uint32(packet[4:8])
	switch {
	case !r.started:
		r.started, r.inSSRC = true, ssrc
	case ssrc != r.inSSRC:
		r.inSSRC = ssrc
		r.restarts++
		r.seqOff = r.lastSeq + 1 - seq
		elapsed := now.Sub(r.lastWall)
		if elapsed < time.Millisecond {
			elapsed = time.Millisecond
		}
		r.tsOff = r.lastTS + uint32(elapsed.Milliseconds()*90) - ts
	}
	outSeq, outTS := seq+r.seqOff, ts+r.tsOff
	binary.BigEndian.PutUint16(packet[2:4], outSeq)
	binary.BigEndian.PutUint32(packet[4:8], outTS)
	r.lastSeq, r.lastTS, r.lastWall = outSeq, outTS, now
}

// bitrateLevels scale the preset bitrate cap. Level 0 is the full preset.
var bitrateLevels = []float64{1.0, 0.75, 0.55, 0.4, 0.28}

// bitrateController lowers the encoder bitrate cap when the receiver reports
// sustained packet loss (typical of congested or weak Wi-Fi) and raises it
// again after a long clean period. Wired LANs normally never leave level 0.
type bitrateController struct {
	level      int
	warmupEnd  time.Time
	lastChange time.Time
	cleanSince time.Time
	badWindows int
}

func newBitrateController(startLevel int, now time.Time) *bitrateController {
	return &bitrateController{level: startLevel, warmupEnd: now.Add(5 * time.Second), lastChange: now, cleanSince: now}
}

// observe evaluates one ~2 s window. loss is the fraction of packets the
// receiver reported lost (0-1); stalled reports viewer-side freezes.
// Because changing FFmpeg bitrate requires restarting the encoder process,
// never step down on zero-loss viewer freezes (which usually come from host
// load or static frames and are made far worse by an encoder restart).
func (c *bitrateController) observe(now time.Time, loss float64, stalled bool) (int, string, bool) {
	if now.Before(c.warmupEnd) {
		return c.level, "", false
	}
	bad := loss >= 0.04 || (stalled && loss >= 0.02)
	if !bad {
		c.badWindows = 0
		if loss >= 0.015 {
			c.cleanSince = now
		}
	} else {
		c.badWindows++
		c.cleanSince = now
	}
	last := len(bitrateLevels) - 1
	switch {
	case c.level < last && (loss >= 0.12 || c.badWindows >= 2):
		c.level++
		c.badWindows = 0
		c.lastChange, c.cleanSince, c.warmupEnd = now, now, now.Add(6*time.Second)
		return c.level, fmt.Sprintf("丢包 %.1f%% 卡顿=%v", loss*100, stalled), true
	case c.level > 0 && now.Sub(c.cleanSince) >= 45*time.Second && now.Sub(c.lastChange) >= 45*time.Second:
		c.level--
		c.lastChange, c.cleanSince, c.warmupEnd = now, now, now.Add(6*time.Second)
		return c.level, "网络稳定 45 秒", true
	}
	return c.level, "", false
}

func scaledBitrate(base, level int) int {
	if level < 0 {
		level = 0
	}
	if level >= len(bitrateLevels) {
		level = len(bitrateLevels) - 1
	}
	return max(int(float64(base)*bitrateLevels[level]), min(base, 1500))
}

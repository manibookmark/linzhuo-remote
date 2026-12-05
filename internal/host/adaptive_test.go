package host

import (
	"encoding/binary"
	"testing"
	"time"
)

func rtpPacket(ssrc uint32, seq uint16, ts uint32) []byte {
	p := make([]byte, 14)
	p[0], p[1] = 0x80, 96
	binary.BigEndian.PutUint16(p[2:4], seq)
	binary.BigEndian.PutUint32(p[4:8], ts)
	binary.BigEndian.PutUint32(p[8:12], ssrc)
	return p
}

func TestRTPRewriterKeepsSequenceAcrossEncoderRestart(t *testing.T) {
	var r rtpRewriter
	now := time.Now()
	var lastSeq uint16
	var lastTS uint32
	for i := range 5 {
		p := rtpPacket(111, 65533+uint16(i), 1000+uint32(i)*1500)
		r.rewrite(p, now.Add(time.Duration(i)*16*time.Millisecond))
		lastSeq, lastTS = binary.BigEndian.Uint16(p[2:4]), binary.BigEndian.Uint32(p[4:8])
	}
	// New FFmpeg process: random SSRC, sequence and timestamp.
	restart := now.Add(500 * time.Millisecond)
	p := rtpPacket(222, 12345, 777777777)
	r.rewrite(p, restart)
	seq, ts := binary.BigEndian.Uint16(p[2:4]), binary.BigEndian.Uint32(p[4:8])
	if seq != lastSeq+1 {
		t.Fatalf("sequence jumped from %d to %d", lastSeq, seq)
	}
	if delta := ts - lastTS; delta < 90*400 || delta > 90*600 {
		t.Fatalf("timestamp advanced by %d ticks, want ~%d", delta, 90*436)
	}
	next := rtpPacket(222, 12346, 777777777+1500)
	r.rewrite(next, restart.Add(16*time.Millisecond))
	if binary.BigEndian.Uint16(next[2:4]) != seq+1 || binary.BigEndian.Uint32(next[4:8]) != ts+1500 {
		t.Fatal("rewriter did not keep the new stream contiguous")
	}
	if r.restarts != 1 {
		t.Fatalf("restarts = %d", r.restarts)
	}
}

func TestBitrateControllerStepsDownOnLossAndRecovers(t *testing.T) {
	start := time.Now()
	c := newBitrateController(0, start)
	at := func(s float64) time.Time { return start.Add(time.Duration(s * float64(time.Second))) }
	if _, _, changed := c.observe(at(2), 0.2, false); changed {
		t.Fatal("changed during warmup")
	}
	if _, _, changed := c.observe(at(6), 0.0, true); changed {
		t.Fatal("zero-loss viewer freeze must not trigger an encoder restart")
	}
	if _, _, changed := c.observe(at(8), 0.0, true); changed {
		t.Fatal("repeated zero-loss viewer freezes must not trigger an encoder restart")
	}
	if _, _, changed := c.observe(at(10), 0.04, false); changed {
		t.Fatal("a single moderate-loss window should not step down")
	}
	if level, _, changed := c.observe(at(12), 0.05, false); !changed || level != 1 {
		t.Fatalf("expected step down to level 1, got %d changed=%v", level, changed)
	}
	if level, _, changed := c.observe(at(20), 0.15, false); !changed || level != 2 {
		t.Fatalf("heavy loss should step down immediately, got %d", level)
	}
	for s := 22.0; s < 64; s += 2 {
		if _, _, changed := c.observe(at(s), 0.0, false); changed {
			t.Fatalf("stepped up too early at %.0fs", s)
		}
	}
	if level, _, changed := c.observe(at(66), 0.0, false); !changed || level != 1 {
		t.Fatalf("expected recovery to level 1 after 45 s clean, got %d changed=%v", level, changed)
	}
	if got := scaledBitrate(10000, 1); got != 7500 {
		t.Fatalf("scaledBitrate = %d", got)
	}
	if got := scaledBitrate(2500, 4); got != 1500 {
		t.Fatalf("scaledBitrate floor = %d", got)
	}
}

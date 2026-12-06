package capture

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestH264RTPPacketizerSingleAndFUA(t *testing.T) {
	p := newH264RTPPacketizer()
	startSeq := p.seq

	sps := []byte{0x67, 0x4d, 0x00, 0x2a, 0x96}
	pps := []byte{0x68, 0xee, 0x3c, 0x80}
	idr := make([]byte, 3000)
	idr[0] = 0x65 // NRI=3, type=5 (IDR)
	for i := 1; i < len(idr); i++ {
		idr[i] = byte(i & 0xff)
	}

	var packets [][]byte
	err := p.Packetize([][]byte{sps, pps, idr}, 90000, func(pkt []byte) error {
		cp := append([]byte(nil), pkt...)
		packets = append(packets, cp)
		return nil
	})
	if err != nil {
		t.Fatalf("Packetize failed: %v", err)
	}
	// Expect SPS (1 pkt) + PPS (1 pkt) + IDR (3000-1 = 2999 bytes / 1136 = 3 FU-A pkts) = 5 packets.
	if len(packets) != 5 {
		t.Fatalf("got %d packets, want 5", len(packets))
	}

	var reassembled []byte
	for i, pkt := range packets {
		if len(pkt) > packetSize {
			t.Fatalf("packet %d size %d exceeds %d", i, len(pkt), packetSize)
		}
		if pkt[0] != 0x80 {
			t.Fatalf("packet %d version byte = 0x%x", i, pkt[0])
		}
		marker := (pkt[1] & 0x80) != 0
		wantMarker := i == len(packets)-1
		if marker != wantMarker {
			t.Fatalf("packet %d marker=%v, want %v", i, marker, wantMarker)
		}
		if pt := pkt[1] & 0x7f; pt != payloadType {
			t.Fatalf("packet %d pt=%d, want %d", i, pt, payloadType)
		}
		seq := binary.BigEndian.Uint16(pkt[2:4])
		if seq != startSeq+uint16(i) {
			t.Fatalf("packet %d seq=%d, want %d", i, seq, startSeq+uint16(i))
		}
		ts := binary.BigEndian.Uint32(pkt[4:8])
		if ts != 90000 {
			t.Fatalf("packet %d ts=%d, want 90000", i, ts)
		}
		if i == 0 && !bytes.Equal(pkt[12:], sps) {
			t.Fatalf("packet 0 payload mismatch SPS")
		}
		if i == 1 && !bytes.Equal(pkt[12:], pps) {
			t.Fatalf("packet 1 payload mismatch PPS")
		}
		if i >= 2 {
			fuInd, fuHdr := pkt[12], pkt[13]
			if fuInd != ((idr[0]&0xE0)|28) {
				t.Fatalf("packet %d FU indicator = 0x%x", i, fuInd)
			}
			isStart := (fuHdr & 0x80) != 0
			isEnd := (fuHdr & 0x40) != 0
			if isStart != (i == 2) || isEnd != (i == len(packets)-1) {
				t.Fatalf("packet %d FU flags start=%v end=%v", i, isStart, isEnd)
			}
			if isStart {
				reassembled = append(reassembled, (fuInd&0xE0)|(fuHdr&0x1F))
			}
			reassembled = append(reassembled, pkt[14:]...)
		}
	}
	if !bytes.Equal(reassembled, idr) {
		t.Fatalf("reassembled IDR length=%d mismatch original length=%d", len(reassembled), len(idr))
	}
}

func TestParseAVCCAndParamSets(t *testing.T) {
	var avcc bytes.Buffer
	writeNAL := func(b []byte) {
		var hdr [4]byte
		binary.BigEndian.PutUint32(hdr[:], uint32(len(b)))
		avcc.Write(hdr[:])
		avcc.Write(b)
	}
	writeNAL([]byte{0x09, 0xf0})             // AUD (should be dropped)
	writeNAL([]byte{0x65, 0x88, 0x84, 0x01}) // IDR
	writeNAL([]byte{0x41, 0x9a, 0x22})       // P-slice

	nals := parseAVCCNALUs(avcc.Bytes(), 4)
	if len(nals) != 2 {
		t.Fatalf("got %d NALs, want 2", len(nals))
	}
	if nals[0][0] != 0x65 || nals[1][0] != 0x41 {
		t.Fatalf("unexpected NAL types: 0x%x, 0x%x", nals[0][0], nals[1][0])
	}

	var ps bytes.Buffer
	for _, set := range [][]byte{{0x67, 0x42, 0x00, 0x1e}, {0x68, 0xce, 0x3c}} {
		var l [2]byte
		binary.BigEndian.PutUint16(l[:], uint16(len(set)))
		ps.Write(l[:])
		ps.Write(set)
	}
	parsed := parseParamSets(ps.Bytes())
	if len(parsed) != 2 || !bytes.Equal(parsed[0], []byte{0x67, 0x42, 0x00, 0x1e}) || !bytes.Equal(parsed[1], []byte{0x68, 0xce, 0x3c}) {
		t.Fatalf("unexpected parsed param sets: %x", parsed)
	}
}

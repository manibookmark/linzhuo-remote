package capture

import (
	"crypto/rand"
	"encoding/binary"
)

// h264RTPPacketizer emits RFC 6184 single-NAL and FU-A H.264 RTP packets
// bounded to packetSize bytes, matching the RTP format consumed by host sessions.
type h264RTPPacketizer struct {
	seq        uint16
	ssrc       uint32
	maxPayload int
	buf        []byte
}

func newH264RTPPacketizer() *h264RTPPacketizer {
	var seed [6]byte
	_, _ = rand.Read(seed[:])
	maxPayload := packetSize - 12
	return &h264RTPPacketizer{
		seq:        binary.BigEndian.Uint16(seed[0:2]),
		ssrc:       binary.BigEndian.Uint32(seed[2:6]),
		maxPayload: maxPayload,
		buf:        make([]byte, packetSize),
	}
}

// parseAVCCNALUs splits an AVCC length-prefixed H.264 buffer (nalLenSize in 1..4)
// into individual NAL unit slices without copying payload bytes.
func parseAVCCNALUs(data []byte, nalLenSize int) [][]byte {
	if nalLenSize < 1 || nalLenSize > 4 {
		nalLenSize = 4
	}
	var out [][]byte
	for len(data) >= nalLenSize {
		var n uint32
		for i := 0; i < nalLenSize; i++ {
			n = (n << 8) | uint32(data[i])
		}
		data = data[nalLenSize:]
		if n == 0 || int(n) > len(data) {
			break
		}
		nal := data[:n]
		data = data[n:]
		// Drop filler/AUD NALs (types 9 and 12) that waste bandwidth and confuse some decoders.
		nalType := nal[0] & 0x1f
		if nalType == 9 || nalType == 12 {
			continue
		}
		out = append(out, nal)
	}
	return out
}

// parseParamSets decodes a packed sequence of [uint16 big-endian len][bytes] parameter sets.
func parseParamSets(data []byte) [][]byte {
	var out [][]byte
	for len(data) >= 2 {
		n := int(binary.BigEndian.Uint16(data[:2]))
		data = data[2:]
		if n <= 0 || n > len(data) {
			break
		}
		out = append(out, data[:n])
		data = data[n:]
	}
	return out
}

// Packetize emits one H.264 access unit (optional parameter sets + slice NALUs)
// as RFC 6184 RTP packets with the given 90 kHz timestamp.
func (p *h264RTPPacketizer) Packetize(nals [][]byte, timestamp uint32, write func([]byte) error) error {
	// Filter any empty slices up front so the marker bit lands strictly on the final packet.
	valid := make([][]byte, 0, len(nals))
	for _, nal := range nals {
		if len(nal) > 0 {
			valid = append(valid, nal)
		}
	}
	if len(valid) == 0 {
		return nil
	}
	for i, nal := range valid {
		isLastNAL := i == len(valid)-1
		if len(nal) <= p.maxPayload {
			if err := p.emitSingle(nal, timestamp, isLastNAL, write); err != nil {
				return err
			}
			continue
		}
		if err := p.emitFUA(nal, timestamp, isLastNAL, write); err != nil {
			return err
		}
	}
	return nil
}

func (p *h264RTPPacketizer) writeHeader(timestamp uint32, marker bool) {
	p.buf[0] = 0x80 // V=2, P=0, X=0, CC=0
	if marker {
		p.buf[1] = 0x80 | byte(payloadType)
	} else {
		p.buf[1] = byte(payloadType)
	}
	binary.BigEndian.PutUint16(p.buf[2:4], p.seq)
	p.seq++
	binary.BigEndian.PutUint32(p.buf[4:8], timestamp)
	binary.BigEndian.PutUint32(p.buf[8:12], p.ssrc)
}

func (p *h264RTPPacketizer) emitSingle(nal []byte, timestamp uint32, marker bool, write func([]byte) error) error {
	p.writeHeader(timestamp, marker)
	copy(p.buf[12:], nal)
	return write(p.buf[:12+len(nal)])
}

func (p *h264RTPPacketizer) emitFUA(nal []byte, timestamp uint32, isLastNAL bool, write func([]byte) error) error {
	nalHeader := nal[0]
	fuIndicator := (nalHeader & 0xE0) | 28 // Keep F and NRI, set type = 28 (FU-A).
	nalType := nalHeader & 0x1F
	body := nal[1:]
	fragMax := p.maxPayload - 2 // Reserve 2 bytes for FU indicator + FU header.
	first := true
	for len(body) > 0 {
		n := len(body)
		if n > fragMax {
			n = fragMax
		}
		last := n == len(body)
		fuHeader := nalType
		if first {
			fuHeader |= 0x80 // S bit
		}
		if last {
			fuHeader |= 0x40 // E bit
		}
		p.writeHeader(timestamp, isLastNAL && last)
		p.buf[12] = fuIndicator
		p.buf[13] = fuHeader
		copy(p.buf[14:], body[:n])
		if err := write(p.buf[:14+n]); err != nil {
			return err
		}
		body = body[n:]
		first = false
	}
	return nil
}

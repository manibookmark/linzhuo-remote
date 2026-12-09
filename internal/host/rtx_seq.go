package host

import (
	"crypto/rand"
	"encoding/binary"
	"sync"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/rtp"
)

const (
	rtxBurstWindow = 20 * time.Millisecond
	rtxBurstMax    = 24
)

// rtxSeqFactory rewrites sequence numbers on actually transmitted RFC 4588 RTX
// packets so they increase monotonically (+1 per sent RTX packet).
//
// Why this is needed: pion/interceptor's default PacketFactoryCopy assigns an
// RTX sequence number from a shared counter for *every* outgoing media packet
// entering the NACK buffer, even though >99.9% of packets on a LAN are never
// retransmitted. On a clean stream, the unused RTX counter silently advances
// modulo 65536; when a loss occurs after (65536*k + 32768..65535) media packets
// (~50% probability), the next RTX packet's sequence number lands *behind* the
// previous RTX packet in 16-bit space and SRTP anti-replay drops every
// retransmission. Re-sequencing on actual RTX emission also ensures repeated
// NACK retries of the same lost media packet never reuse a duplicate SRTP seq.
//
// Registration order matters: in interceptor.Chain.BindLocalStream, earlier
// interceptors wrap the underlying SRTP writer directly, so this factory MUST
// be registered *before* webrtc.ConfigureNackWithOptions so nack.Responder's
// resendPacket writes pass through it.
type rtxSeqFactory struct {
	initialSeq func() uint16
}

func newRTXSeqFactory() *rtxSeqFactory {
	return &rtxSeqFactory{initialSeq: randomUint16}
}

func (f *rtxSeqFactory) NewInterceptor(_ string) (interceptor.Interceptor, error) {
	initSeq := f.initialSeq
	if initSeq == nil {
		initSeq = randomUint16
	}
	return &rtxSeqInterceptor{initialSeq: initSeq}, nil
}

type rtxSeqInterceptor struct {
	interceptor.NoOp
	initialSeq func() uint16
}

func (r *rtxSeqInterceptor) BindLocalStream(info *interceptor.StreamInfo, writer interceptor.RTPWriter) interceptor.RTPWriter {
	if info == nil || info.SSRCRetransmission == 0 {
		return writer
	}
	rtxSSRC := info.SSRCRetransmission
	var mu sync.Mutex
	nextSeq := r.initialSeq()
	var windowStart time.Time
	var windowSent int

	return interceptor.RTPWriterFunc(func(header *rtp.Header, payload []byte, attributes interceptor.Attributes) (int, error) {
		if header == nil || header.SSRC != rtxSSRC {
			return writer.Write(header, payload, attributes)
		}
		// Clone before rewriting so concurrent resends never mutate the
		// packet header retained inside nack.Responder's ring buffer.
		hdr := header.Clone()
		mu.Lock()
		now := time.Now()
		if windowStart.IsZero() || now.Sub(windowStart) >= rtxBurstWindow {
			windowStart = now
			windowSent = 0
		}
		if windowSent >= rtxBurstMax {
			mu.Unlock()
			return len(payload), nil
		}
		windowSent++
		hdr.SequenceNumber = nextSeq
		nextSeq++
		n, err := writer.Write(&hdr, payload, attributes)
		mu.Unlock()
		return n, err
	})
}

func randomUint16() uint16 {
	var b [2]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 1
	}
	return binary.BigEndian.Uint16(b[:])
}

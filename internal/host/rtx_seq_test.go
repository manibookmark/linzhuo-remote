package host

import (
	"encoding/binary"
	"sync"
	"testing"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/interceptor/pkg/nack"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
)

func TestRTXSeqInterceptorMonotonicAcross50kMediaPackets(t *testing.T) {
	const (
		mediaSSRC uint32 = 0x11223344
		rtxSSRC   uint32 = 0x55667788
		mediaPT   uint8  = 96
		rtxPT     uint8  = 97
		startSeq  uint16 = 65534 // also exercise uint16 wrap-around
	)

	rtxFactory := &rtxSeqFactory{initialSeq: func() uint16 { return startSeq }}
	rtxI, err := rtxFactory.NewInterceptor("test")
	if err != nil {
		t.Fatal(err)
	}
	nackFactory, err := nack.NewResponderInterceptor(nack.ResponderSize(4096))
	if err != nil {
		t.Fatal(err)
	}
	nackI, err := nackFactory.NewInterceptor("test")
	if err != nil {
		t.Fatal(err)
	}
	defer rtxI.Close()
	defer nackI.Close()

	// Chain in the exact same order as host.go: rtxSeq BEFORE nack.Responder.
	chain := interceptor.NewChain([]interceptor.Interceptor{rtxI, nackI})

	type capturedRTX struct {
		seq uint16
		osn uint16
		pt  uint8
	}
	var (
		mu          sync.Mutex
		mediaCount  int
		rtxCaptured []capturedRTX
		rtxNotify   = make(chan capturedRTX, 16)
	)

	sink := interceptor.RTPWriterFunc(func(header *rtp.Header, payload []byte, _ interceptor.Attributes) (int, error) {
		if header.SSRC == rtxSSRC {
			var osn uint16
			if len(payload) >= 2 {
				osn = binary.BigEndian.Uint16(payload[:2])
			}
			item := capturedRTX{seq: header.SequenceNumber, osn: osn, pt: header.PayloadType}
			mu.Lock()
			rtxCaptured = append(rtxCaptured, item)
			mu.Unlock()
			rtxNotify <- item
			return len(payload), nil
		}
		mediaCount++
		return len(payload), nil
	})

	info := &interceptor.StreamInfo{
		SSRC:                      mediaSSRC,
		SSRCRetransmission:        rtxSSRC,
		PayloadType:               mediaPT,
		PayloadTypeRetransmission: rtxPT,
		RTCPFeedback:              []interceptor.RTCPFeedback{{Type: "nack"}},
	}
	writer := chain.BindLocalStream(info, sink)
	defer chain.UnbindLocalStream(info)

	// Wire an RTCP reader that delivers synthetic NACK packets on demand.
	nackFeed := make(chan []byte, 4)
	rtcpReader := chain.BindRTCPReader(interceptor.RTCPReaderFunc(func(b []byte, a interceptor.Attributes) (int, interceptor.Attributes, error) {
		raw := <-nackFeed
		return copy(b, raw), a, nil
	}))

	sendNACK := func(seqs ...uint16) {
		t.Helper()
		pkt := &rtcp.TransportLayerNack{
			SenderSSRC: 0x99999999,
			MediaSSRC:  mediaSSRC,
			Nacks:      rtcp.NackPairsFromSequenceNumbers(seqs),
		}
		raw, err := pkt.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		nackFeed <- raw
		buf := make([]byte, 1500)
		if _, _, err := rtcpReader.Read(buf, nil); err != nil {
			t.Fatal(err)
		}
	}

	waitRTX := func(wantCount int) []capturedRTX {
		t.Helper()
		deadline := time.After(2 * time.Second)
		got := make([]capturedRTX, 0, wantCount)
		for len(got) < wantCount {
			select {
			case item := <-rtxNotify:
				got = append(got, item)
			case <-deadline:
				t.Fatalf("timed out waiting for %d RTX packets (got %d)", wantCount, len(got))
			}
		}
		return got
	}

	payload := []byte{0x65, 0x01, 0x02, 0x03}
	sendMedia := func(seq uint16) {
		hdr := &rtp.Header{
			Version:        2,
			PayloadType:    mediaPT,
			SequenceNumber: seq,
			Timestamp:      uint32(seq) * 1500,
			SSRC:           mediaSSRC,
		}
		if _, err := writer.Write(hdr, payload, nil); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Send 200 initial packets, then NACK seq 150.
	for i := range 200 {
		sendMedia(uint16(i))
	}
	sendNACK(150)
	first := waitRTX(1)[0]
	if first.pt != rtxPT || first.osn != 150 || first.seq != startSeq {
		t.Fatalf("first RTX = %+v, want pt=%d osn=150 seq=%d", first, rtxPT, startSeq)
	}

	// 2. Send 50,000 clean media packets (50,000 mod 65536 = -15,536 signed diff,
	//    which broke Pion's default RTX sequencer via SRTP anti-replay).
	for i := 200; i < 50200; i++ {
		sendMedia(uint16(i))
	}
	if mediaCount != 50200 {
		t.Fatalf("mediaCount = %d, want 50200", mediaCount)
	}

	// 3. NACK two recent packets after the 50,000-packet clean span.
	sendNACK(50190, 50191)
	second := waitRTX(2)
	wantSeq1 := uint16(65535)
	wantSeq2 := uint16(0) // wrapped cleanly
	if second[0].seq != wantSeq1 || second[0].osn != 50190 {
		t.Fatalf("second[0] RTX = %+v, want seq=%d osn=50190", second[0], wantSeq1)
	}
	if second[1].seq != wantSeq2 || second[1].osn != 50191 {
		t.Fatalf("second[1] RTX = %+v, want seq=%d osn=50191", second[1], wantSeq2)
	}

	// 4. Re-NACK the same lost packet after nack.Responder's resend cooldown
	//    (5ms when RTT=0) and verify it receives a fresh monotonic RTX seq.
	time.Sleep(15 * time.Millisecond)
	sendNACK(50191)
	retry := waitRTX(1)[0]
	wantSeq3 := uint16(1)
	if retry.seq != wantSeq3 || retry.osn != 50191 {
		t.Fatalf("retry RTX = %+v, want seq=%d osn=50191", retry, wantSeq3)
	}
}

func TestRTXSeqInterceptorSkipsStreamsWithoutRTX(t *testing.T) {
	i, err := newRTXSeqFactory().NewInterceptor("test")
	if err != nil {
		t.Fatal(err)
	}
	called := false
	base := interceptor.RTPWriterFunc(func(header *rtp.Header, payload []byte, _ interceptor.Attributes) (int, error) {
		called = true
		return len(payload), nil
	})
	wrapped := i.BindLocalStream(&interceptor.StreamInfo{SSRC: 0x1234}, base)
	if _, err := wrapped.Write(&rtp.Header{SSRC: 0x1234, SequenceNumber: 7}, []byte{1, 2}, nil); err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Fatal("non-RTX stream writer was not invoked")
	}
}

func TestRTXSeqInterceptorNormalMediaZeroAlloc(t *testing.T) {
	i, err := newRTXSeqFactory().NewInterceptor("test")
	if err != nil {
		t.Fatal(err)
	}
	base := interceptor.RTPWriterFunc(func(_ *rtp.Header, payload []byte, _ interceptor.Attributes) (int, error) {
		return len(payload), nil
	})
	wrapped := i.BindLocalStream(&interceptor.StreamInfo{
		SSRC:               0x11111111,
		SSRCRetransmission: 0x22222222,
	}, base)
	hdr := &rtp.Header{SSRC: 0x11111111, SequenceNumber: 1}
	payload := []byte{1, 2, 3, 4}
	allocs := testing.AllocsPerRun(1000, func() {
		if _, err := wrapped.Write(hdr, payload, nil); err != nil {
			t.Fatal(err)
		}
	})
	if allocs != 0 {
		t.Fatalf("normal media pass-through allocated %.2f times/op, want 0", allocs)
	}
}

func TestRTXSeqInterceptorCapsNACKStormBurst(t *testing.T) {
	i, err := (&rtxSeqFactory{initialSeq: func() uint16 { return 100 }}).NewInterceptor("test")
	if err != nil {
		t.Fatal(err)
	}
	var seqs []uint16
	base := interceptor.RTPWriterFunc(func(h *rtp.Header, payload []byte, _ interceptor.Attributes) (int, error) {
		seqs = append(seqs, h.SequenceNumber)
		return len(payload), nil
	})
	wrapped := i.BindLocalStream(&interceptor.StreamInfo{
		SSRC:               0x11111111,
		SSRCRetransmission: 0x22222222,
	}, base)
	payload := []byte{0, 1, 2, 3}
	for k := range 80 {
		if _, err := wrapped.Write(&rtp.Header{SSRC: 0x22222222, SequenceNumber: uint16(k)}, payload, nil); err != nil {
			t.Fatal(err)
		}
	}
	if len(seqs) != rtxBurstMax {
		t.Fatalf("RTX burst emitted %d packets, want cap %d", len(seqs), rtxBurstMax)
	}
	for idx, seq := range seqs {
		if seq != uint16(100+idx) {
			t.Fatalf("seqs[%d] = %d, want %d (strictly monotonic)", idx, seq, 100+idx)
		}
	}
}

func TestRTXSeqInterceptorSuppressesRTXOnPLIAndCongestion(t *testing.T) {
	f := &rtxSeqFactory{initialSeq: func() uint16 { return 200 }}
	i, err := f.NewInterceptor("test")
	if err != nil {
		t.Fatal(err)
	}
	var seqs []uint16
	base := interceptor.RTPWriterFunc(func(h *rtp.Header, payload []byte, _ interceptor.Attributes) (int, error) {
		seqs = append(seqs, h.SequenceNumber)
		return len(payload), nil
	})
	wrapped := i.BindLocalStream(&interceptor.StreamInfo{
		SSRC:               0x11111111,
		SSRCRetransmission: 0x22222222,
	}, base)
	payload := []byte{0, 1, 2, 3}

	// Suppressing RTX right after a PLI drops stale retransmissions cleanly
	// without advancing nextSeq.
	f.suppressFor(40 * time.Millisecond)
	for k := range 20 {
		if _, err := wrapped.Write(&rtp.Header{SSRC: 0x22222222, SequenceNumber: uint16(k)}, payload, nil); err != nil {
			t.Fatal(err)
		}
	}
	if len(seqs) != 0 {
		t.Fatalf("suppressed RTX emitted %d packets, want 0", len(seqs))
	}

	// Under congestion, RTX bursts are further capped to rtxBurstCongested.
	f.suppressFor(0)
	f.setCongested(true)
	for k := range 20 {
		if _, err := wrapped.Write(&rtp.Header{SSRC: 0x22222222, SequenceNumber: uint16(k)}, payload, nil); err != nil {
			t.Fatal(err)
		}
	}
	if len(seqs) != rtxBurstCongested {
		t.Fatalf("congested RTX emitted %d packets, want cap %d", len(seqs), rtxBurstCongested)
	}
	for idx, seq := range seqs {
		if seq != uint16(200+idx) {
			t.Fatalf("seqs[%d] = %d, want %d (monotonic after suppression)", idx, seq, 200+idx)
		}
	}
}

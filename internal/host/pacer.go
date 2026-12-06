package host

import (
	"context"
	"time"
)

// burstPacer smooths large single-frame RTP bursts (especially 1080p/1440p IDR
// keyframes of 60-150 packets) so they do not overwhelm Wi-Fi router queues.
// Small P-frames (<= freeBurst packets) pass through with zero added latency.
type burstPacer struct {
	freeBurst int
	chunkSize int
	interval  time.Duration

	burstPkts int
	lastTick  time.Time
	timer     *time.Timer
}

func newBurstPacer(wired bool) *burstPacer {
	if wired {
		// Gigabit Ethernet absorbs normal P-frames without queueing, but large
		// 1440p/4K IDR bursts (>48 packets / ~55 KB) can still overflow UDP
		// receive buffers on older or software-decoding controllers.
		return &burstPacer{freeBurst: 48, chunkSize: 24, interval: 500 * time.Microsecond}
	}
	return &burstPacer{
		freeBurst: 16,
		chunkSize: 10,
		interval:  time.Millisecond,
	}
}

func (p *burstPacer) close() {
	if p.timer != nil {
		p.timer.Stop()
	}
}

// pace waits briefly between chunks of a large burst, then records the packet.
func (p *burstPacer) pace(ctx context.Context, marker bool) error {
	now := time.Now()
	if p.lastTick.IsZero() || now.Sub(p.lastTick) >= 4*time.Millisecond {
		p.burstPkts = 0
		p.lastTick = now
	}
	p.burstPkts++
	if p.burstPkts > p.freeBurst && (p.burstPkts-p.freeBurst)%p.chunkSize == 0 {
		elapsed := now.Sub(p.lastTick)
		if wait := p.interval - elapsed; wait > 0 {
			if p.timer == nil {
				p.timer = time.NewTimer(wait)
			} else {
				p.timer.Reset(wait)
			}
			select {
			case <-ctx.Done():
				p.timer.Stop()
				return ctx.Err()
			case <-p.timer.C:
			}
			p.lastTick = time.Now()
		} else {
			p.lastTick = now
		}
	}
	if marker {
		p.burstPkts = 0
	}
	return nil
}

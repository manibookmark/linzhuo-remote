package capture

import (
	"context"
	"errors"
	"fmt"
	"sync"
)

// ErrLiveBitrateUnsupported means no live bitrate control is active.
var ErrLiveBitrateUnsupported = errors.New("live bitrate control is unavailable")

// BitrateUpdates controls the video bitrate for one call to Start. The active
// backend determines whether it can apply the change while streaming.
type BitrateUpdates struct {
	mu          sync.Mutex
	target      *bitrateTarget
	appliedKbps int
}

type bitrateTarget struct {
	ctx      context.Context
	requests chan bitrateRequest
}

type bitrateRequest struct {
	ctx    context.Context
	kbps   int
	result chan error
}

// NewBitrateUpdates creates a controller for one invocation of Start.
func NewBitrateUpdates() *BitrateUpdates {
	return &BitrateUpdates{}
}

// Available reports whether the running backend accepts live bitrate requests.
func (b *BitrateUpdates) Available() bool {
	target := b.activeTarget()
	return target != nil && target.ctx.Err() == nil
}

// Set returns after the backend accepts or rejects the requested bitrate, or
// when the caller's context ends. Cancellation does not undo an update the
// encoder has already begun. Call this outside Start's packet callback so
// capture output can keep draining while the encoder applies the change.
func (b *BitrateUpdates) Set(ctx context.Context, kbps int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if kbps < minBitrateKbps || kbps > maxBitrateKbps {
		return fmt.Errorf("invalid bitrate %d kbps", kbps)
	}
	target := b.activeTarget()
	if target == nil {
		return ErrLiveBitrateUnsupported
	}
	request := bitrateRequest{ctx: ctx, kbps: kbps, result: make(chan error, 1)}
	select {
	case target.requests <- request:
	case <-target.ctx.Done():
		return target.ctx.Err()
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-request.result:
		return err
	case <-target.ctx.Done():
		return target.ctx.Err()
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (b *BitrateUpdates) activeTarget() *bitrateTarget {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.target
}

func (b *BitrateUpdates) currentOr(initialKbps int) int {
	if b == nil {
		return initialKbps
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.appliedKbps == 0 {
		return initialKbps
	}
	return b.appliedKbps
}

// bind runs updates independently from packet delivery. Its cleanup must join
// the worker before the backend releases its encoder.
func (b *BitrateUpdates) bind(ctx context.Context, apply func(int) error) func() {
	if b == nil {
		return func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	target := &bitrateTarget{ctx: ctx, requests: make(chan bitrateRequest)}
	b.mu.Lock()
	b.target = target
	b.mu.Unlock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			select {
			case <-ctx.Done():
				return
			case request := <-target.requests:
				err := request.ctx.Err()
				if err == nil {
					err = ctx.Err()
				}
				if err == nil {
					err = apply(request.kbps)
					if err == nil {
						b.mu.Lock()
						b.appliedKbps = request.kbps
						b.mu.Unlock()
					}
				}
				request.result <- err
			}
		}
	}()
	return func() {
		cancel()
		<-done
		b.mu.Lock()
		if b.target == target {
			b.target = nil
		}
		b.mu.Unlock()
	}
}

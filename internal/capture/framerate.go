package capture

import "sync"

// FrameRateUpdates allows a native capture backend to change its encode rate
// while continuing to capture at the preset's maximum rate.
type FrameRateUpdates struct {
	maxFPS int
	mu     sync.Mutex
	fps    int
	apply  func(int)
}

func NewFrameRateUpdates(maxFPS int) *FrameRateUpdates {
	return &FrameRateUpdates{maxFPS: maxFPS}
}

// TrySet updates the native frame gate while the backend is active. An
// accepted rate is retained if Start needs to select another backend.
func (r *FrameRateUpdates) TrySet(fps int) bool {
	if r == nil || fps < 1 || fps > r.maxFPS {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.apply == nil {
		return false
	}
	r.apply(fps)
	r.fps = fps
	return true
}

func (r *FrameRateUpdates) currentOr(initialFPS int) int {
	if r == nil {
		return initialFPS
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fps == 0 {
		return initialFPS
	}
	return r.fps
}

func (r *FrameRateUpdates) bind(apply func(int)) func() {
	if r == nil {
		return func() {}
	}
	r.mu.Lock()
	r.apply = apply
	r.mu.Unlock()
	return func() {
		r.mu.Lock()
		r.apply = nil
		r.mu.Unlock()
	}
}

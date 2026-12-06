//go:build !windows && !darwin

package capture

// PrepareSessionAudio is a no-op outside Windows.
func PrepareSessionAudio() func() { return func() {} }

// RestorePendingAudioRouting is a no-op outside Windows.
func RestorePendingAudioRouting() {}

// EnsurePlaybackOffCable is a no-op outside Windows.
func EnsurePlaybackOffCable() bool { return false }

// SessionAudioActive is always false outside Windows.
func SessionAudioActive() bool { return false }

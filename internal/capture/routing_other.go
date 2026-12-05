//go:build !windows

package capture

// PrepareSessionAudio is a no-op outside Windows.
func PrepareSessionAudio() func() { return func() {} }

// RestorePendingAudioRouting is a no-op outside Windows.
func RestorePendingAudioRouting() {}

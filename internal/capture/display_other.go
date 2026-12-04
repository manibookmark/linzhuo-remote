//go:build !windows

package capture

func canCaptureAtNativeSize(Config) bool { return false }
func keepDisplayAwake() func()           { return func() {} }

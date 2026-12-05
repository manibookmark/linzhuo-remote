//go:build !windows

package capture

import "runtime"

func canCaptureAtNativeSize(Config) bool { return false }
func keepDisplayAwake() func()           { return func() {} }

// PrimaryDisplayInfo reports display geometry and GPU vendor when available.
func PrimaryDisplayInfo() (width, height int, gpuVendor string) {
	if runtime.GOOS == "darwin" {
		return 0, 0, "apple"
	}
	return 0, 0, ""
}

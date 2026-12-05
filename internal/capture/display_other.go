//go:build !windows

package capture

import "runtime"

func canCaptureAtNativeSize(Config) bool { return false }
func canCaptureAtNativeSizeForOutput(Config, DXGIOutputInfo, bool) bool {
	return false
}
func keepDisplayAwake() func()           { return func() {} }

// WakeDisplay is a no-op on non-Windows hosts.
func WakeDisplay() {}

// DesktopDiagnostics returns basic display diagnostics on non-Windows hosts.
func DesktopDiagnostics() DesktopDiag {
	w, h, gpu := PrimaryDisplayInfo()
	var adapters []string
	if gpu != "" {
		adapters = []string{gpu}
	}
	return DesktopDiag{Width: w, Height: h, Adapters: adapters}
}

// PrimaryDisplayInfo reports display geometry and GPU vendor when available.
func PrimaryDisplayInfo() (width, height int, gpuVendor string) {
	if runtime.GOOS == "darwin" {
		return 0, 0, "apple"
	}
	return 0, 0, ""
}

package capture

import (
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var captureUser32 = syscall.NewLazyDLL("user32.dll")
var captureKernel32 = syscall.NewLazyDLL("kernel32.dll")
var captureMonitorCount = captureUser32.NewProc("GetSystemMetrics")
var captureDisplayMode = captureUser32.NewProc("EnumDisplaySettingsW")
var captureDisplayDevice = captureUser32.NewProc("EnumDisplayDevicesW")
var captureSetExecState = captureKernel32.NewProc("SetThreadExecutionState")

// keepDisplayAwake prevents Windows from turning off the display during an
// active remote capture session, which otherwise pauses DXGI Desktop Duplication.
func keepDisplayAwake() func() {
	const (
		esContinuous      = 0x80000000
		esSystemRequired  = 0x00000001
		esDisplayRequired = 0x00000002
	)
	_, _, _ = captureSetExecState.Call(esContinuous | esSystemRequired | esDisplayRequired)
	return func() {
		_, _, _ = captureSetExecState.Call(esContinuous)
	}
}

// displayMode is the Win32 DEVMODEW layout. The current mode reports
// physical pixels regardless of the desktop application's DPI awareness.
type displayMode struct {
	deviceName                 [32]uint16
	specVersion, driverVersion uint16
	size, driverExtra          uint16
	fields                     uint32
	displayFields              [16]byte
	color, duplex, yResolution int16
	ttOption, collate          int16
	formName                   [32]uint16
	logPixels                  uint16
	bitsPerPixel               uint32
	width, height              uint32
	remainingFields            [10]uint32
}

func canCaptureAtNativeSize(config Config) bool {
	const smCMonitors = 80
	const enumCurrentSettings = 0xffffffff
	// Only bypass the scaler when the sole real monitor is this capture's
	// default monitor. Display selection can otherwise differ across adapters.
	count, _, _ := captureMonitorCount.Call(smCMonitors)
	if config.Display != "0" || count != 1 {
		return false
	}
	mode := displayMode{}
	mode.size = uint16(unsafe.Sizeof(mode))
	ok, _, _ := captureDisplayMode.Call(0, enumCurrentSettings, uintptr(unsafe.Pointer(&mode)))
	return ok != 0 && mode.width >= 2 && mode.height >= 2 && mode.width%2 == 0 && mode.height%2 == 0 &&
		mode.width <= uint32(config.Width) && mode.height <= uint32(config.Height)
}

type displayDeviceW struct {
	cb           uint32
	deviceName   [32]uint16
	deviceString [128]uint16
	stateFlags   uint32
	deviceID     [128]uint16
	deviceKey    [128]uint16
}

// PrimaryDisplayInfo returns the primary monitor's physical pixel dimensions
// and the detected GPU vendor ("nvidia", "amd", "intel", "software", or "").
func PrimaryDisplayInfo() (width, height int, gpuVendor string) {
	const enumCurrentSettings = 0xffffffff
	mode := displayMode{}
	mode.size = uint16(unsafe.Sizeof(mode))
	if ok, _, _ := captureDisplayMode.Call(0, enumCurrentSettings, uintptr(unsafe.Pointer(&mode))); ok != 0 {
		if mode.width >= 2 && mode.height >= 2 {
			width = int(mode.width) &^ 1
			height = int(mode.height) &^ 1
		}
	}
	const displayDeviceActive = 0x00000001
	const displayDevicePrimary = 0x00000004
	var dev displayDeviceW
	for i := uintptr(0); i < 16; i++ {
		dev = displayDeviceW{cb: uint32(unsafe.Sizeof(dev))}
		ok, _, _ := captureDisplayDevice.Call(0, i, uintptr(unsafe.Pointer(&dev)), 0)
		if ok == 0 {
			break
		}
		if dev.stateFlags&displayDeviceActive == 0 {
			continue
		}
		vendor := classifyGPUVendor(windows.UTF16ToString(dev.deviceString[:]))
		if dev.stateFlags&displayDevicePrimary != 0 && vendor != "" {
			return width, height, vendor
		}
		if gpuVendor == "" && vendor != "" {
			gpuVendor = vendor
		}
	}
	return width, height, gpuVendor
}

func classifyGPUVendor(name string) string {
	low := strings.ToLower(name)
	switch {
	case strings.Contains(low, "nvidia"), strings.Contains(low, "geforce"), strings.Contains(low, "quadro"), strings.Contains(low, "rtx"):
		return "nvidia"
	case strings.Contains(low, "amd"), strings.Contains(low, "radeon"):
		return "amd"
	case strings.Contains(low, "intel"):
		return "intel"
	case strings.Contains(low, "microsoft basic"), strings.Contains(low, "llvmpipe"):
		return "software"
	default:
		return ""
	}
}

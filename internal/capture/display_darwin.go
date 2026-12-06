//go:build darwin

package capture

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"sync"

	"github.com/ebitengine/purego"
)

type macDisplayAPI struct {
	mainDisplay       func() uint32
	copyDisplayMode   func(uint32) uintptr
	modeGetPixelWidth func(uintptr) uint64
	modeGetPixelHgt   func(uintptr) uint64
	modeRelease       func(uintptr)
	pixelsWide        func(uint32) uint64
	pixelsHigh        func(uint32) uint64
}

var loadMacDisplayAPI = sync.OnceValues(func() (*macDisplayAPI, error) {
	cg, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return nil, err
	}
	api := &macDisplayAPI{}
	if sym, err := purego.Dlsym(cg, "CGMainDisplayID"); err == nil {
		purego.RegisterFunc(&api.mainDisplay, sym)
	}
	if sym, err := purego.Dlsym(cg, "CGDisplayCopyDisplayMode"); err == nil {
		purego.RegisterFunc(&api.copyDisplayMode, sym)
	}
	if sym, err := purego.Dlsym(cg, "CGDisplayModeGetPixelWidth"); err == nil {
		purego.RegisterFunc(&api.modeGetPixelWidth, sym)
	}
	if sym, err := purego.Dlsym(cg, "CGDisplayModeGetPixelHeight"); err == nil {
		purego.RegisterFunc(&api.modeGetPixelHgt, sym)
	}
	if sym, err := purego.Dlsym(cg, "CGDisplayModeRelease"); err == nil {
		purego.RegisterFunc(&api.modeRelease, sym)
	}
	if sym, err := purego.Dlsym(cg, "CGDisplayPixelsWide"); err == nil {
		purego.RegisterFunc(&api.pixelsWide, sym)
	}
	if sym, err := purego.Dlsym(cg, "CGDisplayPixelsHigh"); err == nil {
		purego.RegisterFunc(&api.pixelsHigh, sym)
	}
	return api, nil
})

// PrimaryDisplayInfo reports physical Retina pixel dimensions and GPU vendor on macOS.
func PrimaryDisplayInfo() (width, height int, gpuVendor string) {
	vendor := "macos"
	if runtime.GOARCH == "arm64" {
		vendor = "apple"
	}
	api, err := loadMacDisplayAPI()
	if err != nil || api == nil || api.mainDisplay == nil {
		return 0, 0, vendor
	}
	id := api.mainDisplay()
	if id == 0 {
		return 0, 0, vendor
	}
	if api.copyDisplayMode != nil && api.modeGetPixelWidth != nil && api.modeGetPixelHgt != nil {
		if mode := api.copyDisplayMode(id); mode != 0 {
			w := int(api.modeGetPixelWidth(mode))
			h := int(api.modeGetPixelHgt(mode))
			if api.modeRelease != nil {
				api.modeRelease(mode)
			}
			if w > 0 && h > 0 {
				return w, h, vendor
			}
		}
	}
	if api.pixelsWide != nil && api.pixelsHigh != nil {
		w := int(api.pixelsWide(id))
		h := int(api.pixelsHigh(id))
		if w > 0 && h > 0 {
			return w, h, vendor
		}
	}
	return 0, 0, vendor
}

func canCaptureAtNativeSize(config Config) bool {
	w, h, _ := PrimaryDisplayInfo()
	return w > 0 && h > 0 && w <= config.Width && h <= config.Height
}

func canCaptureAtNativeSizeForOutput(config Config, _ DXGIOutputInfo, _ bool) bool {
	return canCaptureAtNativeSize(config)
}

// keepDisplayAwake prevents macOS display and idle sleep during an active remote session.
func keepDisplayAwake() func() {
	cmd := exec.Command("/usr/bin/caffeinate", "-d", "-i", "-w", strconv.Itoa(os.Getpid()))
	if err := cmd.Start(); err != nil {
		return func() {}
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
				_, _ = cmd.Process.Wait()
			}
		})
	}
}

// WakeDisplay nudges macOS to wake a sleeping monitor before capture starts.
func WakeDisplay() {
	cmd := exec.Command("/usr/bin/caffeinate", "-u", "-t", "2")
	if err := cmd.Start(); err == nil {
		go func() { _ = cmd.Wait() }()
	}
}

// NudgeDesktopFrame is a no-op on macOS (ScreenCaptureKit emits initial frames immediately).
func NudgeDesktopFrame() {}

// FindRDPSessionToReclaim is a Windows RDP concept; no-op on macOS.
func FindRDPSessionToReclaim() (uint32, string, string) { return 0, "", "" }

// ReclaimSessionToConsole is a Windows RDP concept; no-op on macOS.
func ReclaimSessionToConsole(uint32) error { return nil }

// DesktopDiagnostics reports macOS display geometry and privacy permission state.
func DesktopDiagnostics() DesktopDiag {
	w, h, vendor := PrimaryDisplayInfo()
	screenOK, accessOK := PlatformPermissions()
	screenText := fmt.Sprintf("%v", screenOK)
	if !screenOK && ScreenPermissionPendingRestart() {
		screenText = "pending-restart"
	}
	var adapters []string
	if vendor != "" {
		adapters = append(adapters, fmt.Sprintf("%s (screen=%s, access=%v)", vendor, screenText, accessOK))
	}
	return DesktopDiag{
		Width:    w,
		Height:   h,
		Adapters: adapters,
	}
}

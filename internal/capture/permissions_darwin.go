//go:build darwin && !cgo

package capture

import (
	"sync"

	"github.com/ebitengine/purego"
)

type macPermAPI struct {
	preflightScreen func() bool
	requestScreen   func() bool
	preflightAccess func() bool
	requestAccess   func() bool
}

var loadMacPermAPI = sync.OnceValues(func() (*macPermAPI, error) {
	cg, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return nil, err
	}
	api := &macPermAPI{}
	if sym, err := purego.Dlsym(cg, "CGPreflightScreenCaptureAccess"); err == nil {
		purego.RegisterFunc(&api.preflightScreen, sym)
	}
	if sym, err := purego.Dlsym(cg, "CGRequestScreenCaptureAccess"); err == nil {
		purego.RegisterFunc(&api.requestScreen, sym)
	}
	if sym, err := purego.Dlsym(cg, "CGPreflightPostEventAccess"); err == nil {
		purego.RegisterFunc(&api.preflightAccess, sym)
	}
	if sym, err := purego.Dlsym(cg, "CGRequestPostEventAccess"); err == nil {
		purego.RegisterFunc(&api.requestAccess, sym)
	}
	return api, nil
})

// PlatformPermissions reports live macOS Screen Recording and Accessibility grants.
func PlatformPermissions() (screenOK, accessOK bool) {
	api, err := loadMacPermAPI()
	if err != nil || api == nil {
		return false, false
	}
	screenOK = api.preflightScreen != nil && api.preflightScreen()
	accessOK = api.preflightAccess != nil && api.preflightAccess()
	return screenOK, accessOK
}

// PlatformPermissionsDetail returns raw macOS TCC probe values for diagnostics.
func PlatformPermissionsDetail() string {
	s, a := PlatformPermissions()
	return "nocgo(screen=" + boolStr(s) + ",access=" + boolStr(a) + ")"
}

// ScreenPermissionPendingRestart is always false in !cgo builds.
func ScreenPermissionPendingRestart() bool { return false }

// SetScreenPermissionPendingRestart is a no-op in !cgo builds.
func SetScreenPermissionPendingRestart(bool) {}

func boolStr(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

// RequestScreenPermission triggers macOS's Screen Recording authorization prompt.
func RequestScreenPermission() bool {
	api, err := loadMacPermAPI()
	if err != nil || api == nil || api.requestScreen == nil {
		return false
	}
	return api.requestScreen()
}

// RequestAccessibilityPermission triggers macOS's Accessibility authorization prompt.
func RequestAccessibilityPermission() bool {
	api, err := loadMacPermAPI()
	if err != nil || api == nil || api.requestAccess == nil {
		return false
	}
	return api.requestAccess()
}

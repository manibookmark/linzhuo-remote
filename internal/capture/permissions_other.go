//go:build !darwin

package capture

// PlatformPermissions reports whether screen recording and input control
// permissions are granted on the current OS (always true outside macOS).
func PlatformPermissions() (screenOK, accessOK bool) {
	return true, true
}

// PlatformPermissionsDetail returns a short diagnostic string for platform permissions.
func PlatformPermissionsDetail() string { return "" }

// RequestScreenPermission is a no-op outside macOS.
func RequestScreenPermission() bool { return true }

// RequestAccessibilityPermission is a no-op outside macOS.
func RequestAccessibilityPermission() bool { return true }

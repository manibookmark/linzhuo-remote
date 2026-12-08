//go:build !windows

package host

// The seed is stored in an owner-only file created with mode 0600.
func protectDiscoverySeed(raw []byte, _ bool) ([]byte, error) { return raw, nil }

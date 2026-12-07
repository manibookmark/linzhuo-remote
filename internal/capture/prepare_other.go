//go:build !linux

package capture

func preparePlatformCapture(*Config) error { return nil }

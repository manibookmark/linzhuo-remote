//go:build !windows && !darwin && !linux

package capture

func PrimaryDisplayInfo() (int, int, string) { return 0, 0, "" }

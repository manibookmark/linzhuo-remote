//go:build !windows && !darwin

package netinfo

import (
	"os"
	"strings"
)

func platformInterfaces() []Interface {
	return genericInterfaces(func(name string) Link {
		if _, err := os.Stat("/sys/class/net/" + name + "/wireless"); err == nil {
			return WiFi
		}
		if looksVirtual(name) {
			return Virtual
		}
		if strings.HasPrefix(name, "en") || strings.HasPrefix(name, "eth") {
			return Wired
		}
		return Unknown
	})
}

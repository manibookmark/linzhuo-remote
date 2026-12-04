package netinfo

import (
	"bufio"
	"context"
	"os/exec"
	"strings"
	"sync"
	"time"
)

var (
	wifiDevicesOnce sync.Once
	wifiDevices     map[string]bool
)

// macWiFiDevices maps BSD device names (for example en0) to Wi-Fi hardware
// ports using networksetup, which ships with every macOS installation.
func macWiFiDevices() map[string]bool {
	wifiDevicesOnce.Do(func() {
		wifiDevices = map[string]bool{}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, "/usr/sbin/networksetup", "-listallhardwareports").Output()
		if err != nil {
			return
		}
		var port string
		scanner := bufio.NewScanner(strings.NewReader(string(out)))
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			switch {
			case strings.HasPrefix(line, "Hardware Port:"):
				port = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(line, "Hardware Port:")))
			case strings.HasPrefix(line, "Device:"):
				device := strings.TrimSpace(strings.TrimPrefix(line, "Device:"))
				if strings.Contains(port, "wi-fi") || strings.Contains(port, "airport") {
					wifiDevices[device] = true
				}
			}
		}
	})
	return wifiDevices
}

func platformInterfaces() []Interface {
	wifi := macWiFiDevices()
	return genericInterfaces(func(name string) Link {
		switch {
		case wifi[name]:
			return WiFi
		case looksVirtual(name):
			return Virtual
		case strings.HasPrefix(name, "en"):
			return Wired
		default:
			return Unknown
		}
	})
}

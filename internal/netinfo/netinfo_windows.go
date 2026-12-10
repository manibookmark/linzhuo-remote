package netinfo

import (
	"net/netip"
	"strconv"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"lanremote/internal/pairing"
)

const (
	ifTypeEthernet         = 6
	ifTypeIEEE80211        = 71
	ifTypePropVirtual      = 53
	ifTypeTunnel           = 131
	ifOperStatusUp         = 1
	gaaFlagIncludeGateways = 0x0080
	gaaFlagSkipAnycast     = 0x0002
	gaaFlagSkipMulticast   = 0x0004
	gaaFlagSkipDNSServer   = 0x0008
)

func platformInterfaces() []Interface {
	size := uint32(16 << 10)
	var buffer []byte
	for range 3 {
		buffer = make([]byte, size)
		err := windows.GetAdaptersAddresses(windows.AF_UNSPEC,
			gaaFlagIncludeGateways|gaaFlagSkipAnycast|gaaFlagSkipMulticast|gaaFlagSkipDNSServer,
			0, (*windows.IpAdapterAddresses)(unsafe.Pointer(&buffer[0])), &size)
		if err == nil {
			break
		}
		if err != windows.ERROR_BUFFER_OVERFLOW {
			return genericInterfaces(func(name string) Link {
				if looksVirtual(name) {
					return Virtual
				}
				return Unknown
			})
		}
		buffer = nil
	}
	if buffer == nil {
		return nil
	}
	var result []Interface
	for adapter := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buffer[0])); adapter != nil; adapter = adapter.Next {
		if adapter.OperStatus != ifOperStatusUp {
			continue
		}
		friendly := windows.UTF16PtrToString(adapter.FriendlyName)
		description := windows.UTF16PtrToString(adapter.Description)
		link := Unknown
		switch adapter.IfType {
		case ifTypeIEEE80211:
			link = WiFi
		case ifTypeEthernet:
			link = Wired
		case ifTypePropVirtual, ifTypeTunnel:
			link = Virtual
		case 24: // software loopback
			continue
		}
		if looksVirtual(friendly, description) {
			link = Virtual
		}
		gateway := adapter.FirstGatewayAddress != nil
		for unicast := adapter.FirstUnicastAddress; unicast != nil; unicast = unicast.Next {
			sockaddr, err := unicast.Address.Sockaddr.Sockaddr()
			if err != nil {
				continue
			}
			var addr netip.Addr
			switch ip := sockaddr.(type) {
			case *syscall.SockaddrInet4:
				addr = netip.AddrFrom4(ip.Addr)
			case *syscall.SockaddrInet6:
				addr = netip.AddrFrom16(ip.Addr).Unmap()
				if addr.Is6() && addr.IsLinkLocalUnicast() {
					zone := friendly
					if zone == "" || (adapter.IfIndex != 0 && adapter.Ipv6IfIndex != adapter.IfIndex) {
						zone = strconv.FormatUint(uint64(adapter.Ipv6IfIndex), 10)
					}
					addr = addr.WithZone(zone)
				}
			default:
				continue
			}
			if !pairing.IsLocal(addr) || addr.IsLoopback() {
				continue
			}
			prefix := netip.PrefixFrom(addr.WithZone(""), int(unicast.OnLinkPrefixLength)).Masked()
			result = append(result, Interface{Name: friendly, Addr: addr, Prefix: prefix, Link: classifyAddress(link, addr, friendly, description), Gateway: gateway})
		}
	}
	return result
}

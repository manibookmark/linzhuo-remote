package netinfo

import (
	"net/netip"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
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
		err := windows.GetAdaptersAddresses(windows.AF_INET,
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
			inet4, ok := sockaddr.(*syscall.SockaddrInet4)
			if !ok {
				continue
			}
			addr := netip.AddrFrom4(inet4.Addr)
			if !addr.IsPrivate() {
				continue
			}
			prefix := netip.PrefixFrom(addr, int(unicast.OnLinkPrefixLength)).Masked()
			result = append(result, Interface{Name: friendly, Addr: addr, Prefix: prefix, Link: link, Gateway: gateway})
		}
	}
	return result
}

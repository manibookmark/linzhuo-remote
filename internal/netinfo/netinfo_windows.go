package netinfo

import (
	"errors"
	"net/netip"
	"strconv"
	"strings"
	"sync"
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

var (
	iphlpapiDLL          = windows.NewLazySystemDLL("iphlpapi.dll")
	getIfEntry2ExProc    = iphlpapiDLL.NewProc("GetIfEntry2Ex")
	getIfEntry2Proc      = iphlpapiDLL.NewProc("GetIfEntry2")
	probeIfEntry2ExOnce  sync.Once
	hasGetIfEntry2Ex     bool
	probeIfEntry2Once    sync.Once
	hasGetIfEntry2       bool
	errIfEntry2ExMissing = errors.New("GetIfEntry2Ex procedure not found")
	ifEntry2Query        = queryIfEntry2
)

// queryIfEntry2 populates row using GetIfEntry2Ex when available (Windows 10
// 1607 / build 14393+) and falls back to GetIfEntry2 (Windows Vista+) on
// earlier Windows 10 builds (1507/1511), Windows 8.1, and Windows 7.
// Calling golang.org/x/sys/windows.GetIfEntry2Ex directly panics in
// LazyProc.mustFind when iphlpapi.dll does not export GetIfEntry2Ex.
func queryIfEntry2(row *windows.MibIfRow2) error {
	return queryIfEntry2With(row, callGetIfEntry2Ex, callGetIfEntry2)
}

func queryIfEntry2With(row *windows.MibIfRow2, callEx, callBasic func(*windows.MibIfRow2) error) error {
	if row == nil {
		return windows.ERROR_INVALID_PARAMETER
	}
	luid, index := row.InterfaceLuid, row.InterfaceIndex
	err := callEx(row)
	if err == nil {
		return nil
	}
	if !shouldFallbackToGetIfEntry2(err) {
		return err
	}
	*row = windows.MibIfRow2{InterfaceLuid: luid, InterfaceIndex: index}
	return callBasic(row)
}

func shouldFallbackToGetIfEntry2(err error) bool {
	return errors.Is(err, errIfEntry2ExMissing) ||
		errors.Is(err, windows.ERROR_PROC_NOT_FOUND) ||
		errors.Is(err, windows.ERROR_CALL_NOT_IMPLEMENTED) ||
		errors.Is(err, windows.ERROR_NOT_SUPPORTED) ||
		errors.Is(err, windows.ERROR_INVALID_PARAMETER)
}

func callGetIfEntry2Ex(row *windows.MibIfRow2) error {
	probeIfEntry2ExOnce.Do(func() {
		hasGetIfEntry2Ex = getIfEntry2ExProc.Find() == nil
	})
	if !hasGetIfEntry2Ex {
		return errIfEntry2ExMissing
	}
	r0, _, _ := syscall.SyscallN(getIfEntry2ExProc.Addr(), uintptr(windows.MibIfEntryNormalWithoutStatistics), uintptr(unsafe.Pointer(row)))
	if code := uint32(r0); code != 0 {
		return syscall.Errno(code)
	}
	return nil
}

func callGetIfEntry2(row *windows.MibIfRow2) error {
	probeIfEntry2Once.Do(func() {
		hasGetIfEntry2 = getIfEntry2Proc.Find() == nil
	})
	if !hasGetIfEntry2 {
		return windows.ERROR_PROC_NOT_FOUND
	}
	r0, _, _ := syscall.SyscallN(getIfEntry2Proc.Addr(), uintptr(unsafe.Pointer(row)))
	if code := uint32(r0); code != 0 {
		return syscall.Errno(code)
	}
	return nil
}

func platformInterfaces() []Interface {
	var result []Interface
	for _, n := range windowsInterfaces() {
		result = append(result, n.Interface)
	}
	return result
}

type windowsInterface struct {
	Interface
	index uint32
	luid  uint64
}

func windowsInterfaces() []windowsInterface {
	var result []windowsInterface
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
			for _, nic := range genericInterfaces(func(name string) Link {
				if looksVirtual(name) {
					return Virtual
				}
				return Unknown
			}) {
				result = append(result, windowsInterface{Interface: nic})
			}
			return result
		}
		buffer = nil
	}
	if buffer == nil {
		return nil
	}
	for adapter := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buffer[0])); adapter != nil; adapter = adapter.Next {
		if adapter.OperStatus != ifOperStatusUp {
			continue
		}
		friendly := windows.UTF16PtrToString(adapter.FriendlyName)
		description := windows.UTF16PtrToString(adapter.Description)
		if adapter.IfType == windows.IF_TYPE_SOFTWARE_LOOPBACK {
			continue
		}
		row := windows.MibIfRow2{InterfaceLuid: adapter.Luid}
		if adapter.Luid != 0 && (adapter.IfType == ifTypeEthernet || adapter.IfType == ifTypeIEEE80211) {
			if ifEntry2Query(&row) != nil {
				row = windows.MibIfRow2{}
			}
		}
		gateway := adapter.FirstGatewayAddress != nil
		var gateway4 netip.Addr
		for g := adapter.FirstGatewayAddress; g != nil; g = g.Next {
			if g.Address.Sockaddr == nil {
				continue
			}
			sa, err := g.Address.Sockaddr.Sockaddr()
			if ip, ok := sa.(*syscall.SockaddrInet4); err == nil && ok {
				gateway4 = netip.AddrFrom4(ip.Addr)
				if gateway4.IsGlobalUnicast() {
					break
				}
			}
		}
		networkID := ""
		if adapter.NetworkGuid != (windows.GUID{}) {
			networkID = adapter.NetworkGuid.String()
		}
		for unicast := adapter.FirstUnicastAddress; unicast != nil; unicast = unicast.Next {
			if unicast.DadState != windows.IpDadStatePreferred {
				continue
			}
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
			index := adapter.IfIndex
			if addr.Is6() {
				index = adapter.Ipv6IfIndex
			}
			link := windowsLink(adapter.IfType, adapter.Luid, index, &row, addr, friendly, description)
			nic := Interface{Name: friendly, Addr: addr, Prefix: prefix, Link: link, Gateway: gateway,
				NetworkID: networkID, IfIndex: index, IPv4Gateway: gateway4}
			result = append(result, windowsInterface{Interface: nic, index: index, luid: adapter.Luid})
		}
	}
	return result
}

// A user may rename the connection. Only a verified physical medium can
// override an incidental hint in the alias, never in the driver description.
func windowsLink(kind uint32, luid uint64, index uint32, row *windows.MibIfRow2, addr netip.Addr, alias, description string) Link {
	const (
		hardware    = 1 << 0
		connector   = 1 << 2
		wirelessLAN = 1
		native80211 = 9
		ethernet    = 14
	)
	desc := strings.ToLower(description)
	aliasLower := strings.ToLower(alias)
	if kind == ifTypePropVirtual || kind == ifTypeTunnel || looksVirtual(desc) || looksLocalVirtual(aliasLower) ||
		strings.Contains(desc, "proxy") || strings.Contains(desc, "虚拟") || strings.Contains(desc, "桥") ||
		strings.Contains(aliasLower, "proxy") || strings.Contains(aliasLower, "虚拟") || strings.Contains(aliasLower, "桥") ||
		classifyAddress(Unknown, addr, alias) == Overlay {
		return classifyAddress(Virtual, addr, alias, description)
	}
	if kind != ifTypeIEEE80211 && kind != ifTypeEthernet || index == 0 || luid == 0 || desc == "" ||
		row.InterfaceLuid != luid || row.InterfaceIndex != index || row.Type != kind || row.OperStatus != ifOperStatusUp {
		return classifyAddress(Unknown, addr, alias, description)
	}
	// MIB_IF_ROW2 flags other than HardwareInterface and ConnectorPresent
	// indicate a filter, endpoint, unauthenticated or unavailable connection.
	if row.InterfaceAndOperStatusFlags&^connector != hardware {
		return classifyAddress(Virtual, addr, alias, description)
	}
	link := Wired
	confirmed := row.PhysicalMediumType == ethernet
	if kind == ifTypeIEEE80211 {
		link = WiFi
		confirmed = row.PhysicalMediumType == native80211 || row.PhysicalMediumType == wirelessLAN
	}
	if !confirmed && (looksVirtual(alias) || row.PhysicalMediumType != 0) {
		return classifyAddress(Virtual, addr, alias, description)
	}
	return classifyAddress(link, addr, description)
}

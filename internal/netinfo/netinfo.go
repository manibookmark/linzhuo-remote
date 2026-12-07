// Package netinfo classifies local network interfaces (wired, Wi-Fi, virtual)
// so hosts can pick the best LAN address and tune streaming for the link.
package netinfo

import (
	"context"
	"net"
	"net/netip"
	"sort"
	"strings"
	"time"
)

// Link describes the physical medium of a local interface.
type Link string

const (
	Wired   Link = "wired"
	WiFi    Link = "wifi"
	Virtual Link = "virtual"
	Unknown Link = "unknown"
)

// Interface is one private IPv4 address on an active local interface.
type Interface struct {
	Name    string
	Addr    netip.Addr
	Prefix  netip.Prefix
	Link    Link
	Gateway bool
}

// virtualHints match adapters created by hypervisors, VPNs, proxies and
// remote-desktop tools. Their addresses are rarely reachable by LAN peers.
var virtualHints = []string{
	"virtual", "hyper-v", "vethernet", "vmware", "vmnet", "virtualbox", "vbox",
	"tap-", "tap ", "tun", "wintun", "wireguard", "tailscale", "zerotier", "openvpn",
	"npcap", "loopback", "parsec", "gameviewer", "radmin", "hamachi", "vpn", "clash",
	"mihomo", "sing-box", "docker", "wsl", "bluetooth", "bridge", "utun", "awdl", "llw",
	"veth", "virbr", "br-",
}

func looksVirtual(names ...string) bool {
	for _, name := range names {
		lower := strings.ToLower(name)
		for _, hint := range virtualHints {
			if strings.Contains(lower, hint) {
				return true
			}
		}
	}
	return false
}

// Interfaces lists private IPv4 addresses on active, non-loopback interfaces.
func Interfaces() []Interface {
	return platformInterfaces()
}

// genericInterfaces enumerates addresses with the standard library and uses
// classify to determine the link type of each interface name.
func genericInterfaces(classify func(name string) Link) []Interface {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var result []Interface
	for _, nic := range ifaces {
		if nic.Flags&net.FlagUp == 0 || nic.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := nic.Addrs()
		if err != nil {
			continue
		}
		for _, address := range addrs {
			prefix, err := netip.ParsePrefix(address.String())
			if err != nil || !prefix.Addr().Is4() || !prefix.Addr().IsPrivate() {
				continue
			}
			result = append(result, Interface{Name: nic.Name, Addr: prefix.Addr(), Prefix: prefix.Masked(), Link: classify(nic.Name)})
		}
	}
	return result
}

// IsDirectLANPeer checks the current prefix of the physical interface the
// listener is bound to. A private address on a routed network isn't enough.
func IsDirectLANPeer(local, remote netip.Addr) bool {
	if local.IsLoopback() {
		return remote.IsLoopback()
	}
	for _, nic := range Interfaces() {
		if nic.directlyConnects(local, remote) {
			return true
		}
	}
	return false
}

func (nic Interface) directlyConnects(local, peer netip.Addr) bool {
	return nic.Addr == local && (nic.Link == Wired || nic.Link == WiFi) &&
		nic.Prefix.Bits() > 0 && nic.Prefix.Contains(peer)
}

func score(i Interface) int {
	s := 0
	switch i.Link {
	case Wired:
		s = 30
	case WiFi:
		s = 20
	case Unknown:
		s = 10
	case Virtual:
		s = 0
	}
	if i.Gateway && i.Link != Virtual {
		s += 15
	}
	return s
}

// Ranked returns candidates ordered from most to least suitable for LAN peers.
func Ranked(candidates []Interface) []Interface {
	ranked := append([]Interface(nil), candidates...)
	sort.SliceStable(ranked, func(a, b int) bool { return score(ranked[a]) > score(ranked[b]) })
	return ranked
}

// Preferred picks the local private IPv4 address peers are most likely to reach.
// The interface carrying the default route wins when it is a physical LAN
// adapter; otherwise (for example a VPN or proxy owns the default route) the
// best ranked physical interface is used. ok reports whether the choice is
// unambiguous enough to make without asking the user.
func Preferred(ctx context.Context) (choice Interface, ok bool) {
	candidates := Interfaces()
	if len(candidates) == 0 {
		return Interface{}, false
	}
	if routed, found := defaultRouteAddr(ctx); found {
		for _, c := range candidates {
			if c.Addr == routed && c.Link != Virtual {
				return c, true
			}
		}
	}
	ranked := Ranked(candidates)
	if len(ranked) == 1 {
		return ranked[0], true
	}
	return ranked[0], score(ranked[0]) > score(ranked[1])
}

func defaultRouteAddr(ctx context.Context) (netip.Addr, bool) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	// UDP connect only selects the outgoing interface; nothing is transmitted.
	probe, err := (&net.Dialer{}).DialContext(ctx, "udp4", "192.0.2.1:9")
	if err != nil {
		return netip.Addr{}, false
	}
	defer probe.Close()
	return probe.LocalAddr().(*net.UDPAddr).AddrPort().Addr().Unmap(), true
}

// LinkOf reports the link type of the interface that owns addr.
func LinkOf(addr netip.Addr) Link {
	for _, c := range Interfaces() {
		if c.Addr == addr {
			return c.Link
		}
	}
	return Unknown
}

// RouteLink reports the link type of the local interface used to reach remote.
func RouteLink(ctx context.Context, remote netip.AddrPort) Link {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	probe, err := (&net.Dialer{}).DialContext(ctx, "udp4", remote.String())
	if err != nil {
		return Unknown
	}
	defer probe.Close()
	return LinkOf(probe.LocalAddr().(*net.UDPAddr).AddrPort().Addr().Unmap())
}

package netinfo

import (
	"context"
	"net/netip"
	"testing"
)

func TestRankedPrefersPhysicalLinksWithGateway(t *testing.T) {
	candidates := []Interface{
		{Name: "vEthernet (WSL)", Addr: netip.MustParseAddr("172.20.0.1"), Link: Virtual},
		{Name: "Tailscale", Addr: netip.MustParseAddr("100.88.1.2"), Link: Overlay, Gateway: true},
		{Name: "WLAN", Addr: netip.MustParseAddr("192.168.10.39"), Link: WiFi, Gateway: true},
		{Name: "Ethernet 2", Addr: netip.MustParseAddr("10.0.0.5"), Link: Wired},
		{Name: "Ethernet", Addr: netip.MustParseAddr("192.168.1.20"), Link: Wired, Gateway: true},
	}
	ranked := Ranked(candidates)
	want := []string{"Ethernet", "WLAN", "Ethernet 2", "Tailscale", "vEthernet (WSL)"}
	for i, name := range want {
		if ranked[i].Name != name {
			t.Fatalf("rank %d = %s, want %s (%+v)", i, ranked[i].Name, name, ranked)
		}
	}
}

func TestLooksVirtual(t *testing.T) {
	for _, name := range []string{"vEthernet (Default Switch)", "VMware Network Adapter VMnet8", "Tailscale", "utun3", "Parsec Virtual Ethernet Adapter"} {
		if !looksVirtual(name) {
			t.Errorf("%q should be virtual", name)
		}
	}
	for _, name := range []string{"Intel(R) Wi-Fi 6E AX211 160MHz", "Realtek PCIe GbE Family Controller", "en0", "WLAN", "以太网"} {
		if looksVirtual(name) {
			t.Errorf("%q should be physical", name)
		}
	}
}

func TestClassifyAddressOverlayAndVirtual(t *testing.T) {
	tests := []struct {
		name  string
		link  Link
		addr  string
		names []string
		want  Link
	}{
		{
			name:  "macOS Tailscale utun CGNAT",
			link:  Virtual,
			addr:  "100.88.1.2",
			names: []string{"utun3"},
			want:  Overlay,
		},
		{
			name:  "macOS Tailscale utun ULA IPv6",
			link:  Virtual,
			addr:  "fd7a:115c:a1e0::1",
			names: []string{"utun3"},
			want:  Overlay,
		},
		{
			name:  "macOS system utun link-local stays virtual",
			link:  Virtual,
			addr:  "fe80::1",
			names: []string{"utun0"},
			want:  Virtual,
		},
		{
			name:  "Windows generic tunnel adapter with CGNAT",
			link:  Virtual,
			addr:  "100.64.22.5",
			names: []string{"CompanyVPN", "Microsoft Tunnel Adapter"},
			want:  Overlay,
		},
		{
			name:  "Windows Tailscale adapter",
			link:  Virtual,
			addr:  "100.100.1.2",
			names: []string{"Tailscale", "Tailscale Tunnel"},
			want:  Overlay,
		},
		{
			name:  "Linux ZeroTier zt adapter",
			link:  Unknown,
			addr:  "10.147.20.5",
			names: []string{"ztks5abc12"},
			want:  Overlay,
		},
		{
			name:  "WSL vEthernet stays virtual",
			link:  Virtual,
			addr:  "172.20.0.1",
			names: []string{"vEthernet (WSL)"},
			want:  Virtual,
		},
		{
			name:  "Docker bridge stays virtual even with CGNAT",
			link:  Virtual,
			addr:  "100.64.0.1",
			names: []string{"docker0"},
			want:  Virtual,
		},
		{
			name:  "Clash TUN stays virtual",
			link:  Virtual,
			addr:  "100.64.0.1",
			names: []string{"Clash", "Clash Tunnel"},
			want:  Virtual,
		},
		{
			name:  "Physical Wi-Fi stays WiFi",
			link:  WiFi,
			addr:  "192.168.10.15",
			names: []string{"en0"},
			want:  WiFi,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyAddress(tc.link, netip.MustParseAddr(tc.addr), tc.names...)
			if got != tc.want {
				t.Fatalf("classifyAddress(%s, %s, %v) = %s, want %s", tc.link, tc.addr, tc.names, got, tc.want)
			}
		})
	}
}

func TestPeerLink(t *testing.T) {
	ifaces := []Interface{
		{Name: "en0", Addr: netip.MustParseAddr("192.168.10.15"), Prefix: netip.MustParsePrefix("192.168.10.0/24"), Link: WiFi},
		{Name: "utun3", Addr: netip.MustParseAddr("100.88.1.2"), Prefix: netip.MustParsePrefix("100.64.0.0/10"), Link: Overlay},
	}
	if got := peerLinkIn(ifaces, netip.MustParseAddr("192.168.10.15"), netip.MustParseAddr("192.168.10.47")); got != WiFi {
		t.Fatalf("same subnet WiFi peer = %s, want wifi", got)
	}
	if got := peerLinkIn(ifaces, netip.MustParseAddr("192.168.10.15"), netip.MustParseAddr("192.168.20.47")); got != Routed {
		t.Fatalf("cross-subnet peer = %s, want routed", got)
	}
	if got := peerLinkIn(ifaces, netip.MustParseAddr("100.88.1.2"), netip.MustParseAddr("100.88.1.9")); got != Overlay {
		t.Fatalf("overlay peer = %s, want vpn", got)
	}
	if got := peerLinkIn(ifaces, netip.MustParseAddr("192.168.10.15"), netip.MustParseAddr("100.88.1.9")); got != Overlay {
		t.Fatalf("remote overlay peer = %s, want vpn", got)
	}
}

func TestDirectLANPeer(t *testing.T) {
	bound := netip.MustParseAddr("192.168.10.7")
	lan := Interface{Addr: bound, Link: WiFi, Prefix: netip.MustParsePrefix("192.168.10.0/24")}
	peer := netip.MustParseAddr("192.168.10.17")
	if !lan.directlyConnects(bound, peer) || lan.directlyConnects(bound, netip.MustParseAddr("192.168.11.17")) ||
		lan.directlyConnects(netip.MustParseAddr("10.0.0.7"), peer) {
		t.Fatal("only the selected interface's directly attached subnet may request a grant")
	}
	lan.Link = Virtual
	if lan.directlyConnects(bound, peer) {
		t.Fatal("tunnel or virtual interface must require a pairing link")
	}
	lan.Link = Overlay
	if lan.directlyConnects(bound, peer) {
		t.Fatal("overlay interface must require a pairing link")
	}
}

func TestLocalInterfacesDoNotPanic(t *testing.T) {
	for _, i := range Interfaces() {
		t.Logf("%-40s %-15s %-8s gateway=%v", i.Name, i.Addr, i.Link, i.Gateway)
	}
	choice, ok := Preferred(context.Background())
	t.Logf("preferred=%+v unambiguous=%v", choice, ok)
}

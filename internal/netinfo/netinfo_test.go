package netinfo

import (
	"context"
	"net/netip"
	"testing"
)

func TestRankedPrefersPhysicalLinksWithGateway(t *testing.T) {
	candidates := []Interface{
		{Name: "vEthernet (WSL)", Addr: netip.MustParseAddr("172.20.0.1"), Link: Virtual},
		{Name: "WLAN", Addr: netip.MustParseAddr("192.168.10.39"), Link: WiFi, Gateway: true},
		{Name: "Ethernet 2", Addr: netip.MustParseAddr("10.0.0.5"), Link: Wired},
		{Name: "Ethernet", Addr: netip.MustParseAddr("192.168.1.20"), Link: Wired, Gateway: true},
	}
	ranked := Ranked(candidates)
	want := []string{"Ethernet", "WLAN", "Ethernet 2", "vEthernet (WSL)"}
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
}

func TestLocalInterfacesDoNotPanic(t *testing.T) {
	for _, i := range Interfaces() {
		t.Logf("%-40s %-15s %-8s gateway=%v", i.Name, i.Addr, i.Link, i.Gateway)
	}
	choice, ok := Preferred(context.Background())
	t.Logf("preferred=%+v unambiguous=%v", choice, ok)
}

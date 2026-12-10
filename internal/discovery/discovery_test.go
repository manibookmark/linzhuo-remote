package discovery

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"lanremote/internal/netinfo"
)

func TestAnnouncementUsesDatagramAddress(t *testing.T) {
	fingerprint := strings.Repeat("Ab", 32)
	msg := fmt.Sprintf(`{"protocol":"lanremote","version":1,"name":" 局域网主机 ","fingerprint":%q,"port":48731,"address":"203.0.113.9:1"}`, fingerprint)
	peer, ok := decode([]byte(msg), netip.MustParseAddr("192.168.4.5"), strings.Repeat("00", 32))
	if !ok || peer.Name != "局域网主机" || peer.Address != "192.168.4.5:48731" || peer.ID != strings.ToLower(fingerprint) || peer.Fingerprint != peer.ID {
		t.Fatalf("unexpected peer: %+v", peer)
	}
	encoded, err := json.Marshal(peer)
	if err != nil || strings.Contains(strings.ToLower(string(encoded)), "fingerprint") {
		t.Fatalf("fingerprint should be absent from UI JSON: %s (%v)", encoded, err)
	}
}

func TestRejectBadAnnouncements(t *testing.T) {
	fingerprint := strings.Repeat("a", 64)
	format := `{"protocol":"lanremote","version":%d,"name":%q,"fingerprint":%q,"port":%d}`
	good := fmt.Sprintf(format, 1, "Room 1", fingerprint, 48731)
	address := netip.MustParseAddr("192.168.4.5")
	tests := []struct {
		name string
		msg  string
		from netip.Addr
		self string
	}{
		{"wrong version", fmt.Sprintf(format, 2, "Room 1", fingerprint, 48731), address, ""},
		{"empty name", fmt.Sprintf(format, 1, " ", fingerprint, 48731), address, ""},
		{"invalid name", fmt.Sprintf(format, 1, "Room\n1", fingerprint, 48731), address, ""},
		{"too-long name", fmt.Sprintf(format, 1, strings.Repeat("远", maxNameRunes+1), fingerprint, 48731), address, ""},
		{"invalid fingerprint", fmt.Sprintf(format, 1, "Room 1", strings.Repeat("G", 64), 48731), address, ""},
		{"zero port", fmt.Sprintf(format, 1, "Room 1", fingerprint, 0), address, ""},
		{"too-large port", fmt.Sprintf(format, 1, "Room 1", fingerprint, 65536), address, ""},
		{"too-large packet", good + strings.Repeat(" ", maxPacketSize), address, ""},
		{"self", good, address, fingerprint},
		{"public IP", good, netip.MustParseAddr("8.8.8.8"), ""},
		{"localhost", good, netip.MustParseAddr("127.0.0.1"), ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if peer, ok := decode([]byte(test.msg), test.from, test.self); ok {
				t.Fatalf("accepted invalid peer: %+v", peer)
			}
		})
	}
}

func TestScopeAndExpiry(t *testing.T) {
	prefix := netip.MustParsePrefix("192.168.4.66/26")
	network := subnet{local: prefix.Addr(), network: prefix.Masked(), broadcast: broadcastAddress(prefix)}
	if network.broadcast != netip.MustParseAddr("192.168.4.127") {
		t.Fatalf("broadcast = %s", network.broadcast)
	}
	s := Service{devices: make(map[string]seenDevice), subnets: []subnet{network}}
	now := time.Now()
	good := Device{ID: "good", Name: "Local peer"}
	s.record(good, netip.MustParseAddr("192.168.4.67"), now)
	s.record(Device{ID: "other subnet"}, netip.MustParseAddr("192.168.4.2"), now)
	s.record(Device{ID: "broadcast"}, network.broadcast, now)
	s.record(Device{ID: "expired"}, netip.MustParseAddr("192.168.4.68"), now.Add(-expiry))
	peers := s.Devices()
	if len(peers) != 1 || peers[0] != good {
		t.Fatalf("unexpected active peers: %+v", peers)
	}
	for i := range maxDevices + 1 {
		s.record(Device{ID: fmt.Sprint(i)}, netip.MustParseAddr("192.168.4.69"), now)
	}
	if got := len(s.Devices()); got != maxDevices {
		t.Fatalf("device count = %d, want %d", got, maxDevices)
	}
}

func TestExclusivePortAndClose(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	local := Device{Name: "test", Address: "127.0.0.1:48731", Fingerprint: strings.Repeat("0", 64)}
	s, err := start(ctx, local, 0, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	port := s.conn.LocalAddr().(*net.UDPAddr).Port
	if duplicate, err := start(ctx, local, port, Options{}); err == nil {
		_ = duplicate.Close()
		t.Fatal("a second service bound to the same port")
	}
	cancel()
	select {
	case <-s.done:
	case <-time.After(2 * time.Second):
		t.Fatal("service did not stop after cancellation")
	}
	if err := s.Close(); err != nil || s.Devices() == nil {
		t.Fatalf("close was not idempotent or empty snapshot was nil: %v", err)
	}
}

func TestDirectedBroadcast(t *testing.T) {
	if os.Getenv("LANREMOTE_DISCOVERY_BROADCAST_TEST") != "1" {
		t.Skip("requires an attached IPv4 LAN")
	}
	networks := localSubnets()
	if len(networks) == 0 {
		t.Skip("no private IPv4 broadcast interfaces")
	}
	service, err := listen(t.Context(), 0, netip.Addr{}, announcement{}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	port := service.conn.LocalAddr().(*net.UDPAddr).AddrPort().Port()
	peerFingerprint := strings.Repeat("f", 64)
	packet, err := json.Marshal(announcement{
		Protocol: protocol, Version: version, Name: "test sender", Fingerprint: peerFingerprint, Port: 48731,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, network := range networks {
		broadcast(network, port, packet)
	}
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	poll := time.NewTicker(10 * time.Millisecond)
	defer poll.Stop()
	for {
		select {
		case <-deadline.C:
			t.Fatal("discovery listener did not receive the LAN broadcast")
		case <-poll.C:
			peers := service.Devices()
			if len(peers) == 0 {
				continue
			}
			address, err := netip.ParseAddrPort(peers[0].Address)
			if err != nil || len(peers) != 1 || peers[0].ID != peerFingerprint || address.Port() != 48731 || !onSubnet(address.Addr(), networks) {
				t.Fatalf("unexpected broadcast peer: %+v", peers)
			}
			return
		}
	}
}

func TestOverlayDiscoveryPriorityAndUnicastProbes(t *testing.T) {
	fp := strings.Repeat("c", 64)
	msg := fmt.Sprintf(`{"protocol":"lanremote","version":1,"name":"MacBook","fingerprint":%q,"port":48731}`, fp)
	overlayIP := netip.MustParseAddr("100.88.1.2")
	lanIP := netip.MustParseAddr("192.168.10.15")

	// CGNAT 100.64.0.0/10 is accepted as a valid private/overlay discovery peer.
	overlayPeer, ok := decode([]byte(msg), overlayIP, "")
	if !ok || overlayPeer.Address != "100.88.1.2:48731" {
		t.Fatalf("decode overlay peer failed: %+v, %v", overlayPeer, ok)
	}
	lanPeer, ok := decode([]byte(msg), lanIP, "")
	if !ok {
		t.Fatal("decode LAN peer failed")
	}

	if !isProbe(probePacket) {
		t.Fatal("probePacket was not recognized as a discovery probe")
	}
	if isProbe([]byte(msg)) {
		t.Fatal("regular announcement should not be recognized as a probe")
	}

	lanPrefix := netip.MustParsePrefix("192.168.10.39/24")
	lanNet := subnet{local: lanPrefix.Addr(), network: lanPrefix.Masked(), broadcast: broadcastAddress(lanPrefix), link: netinfo.WiFi}
	s := Service{
		devices:      make(map[string]seenDevice),
		subnets:      []subnet{lanNet},
		probeTargets: make(map[netip.Addr]time.Time),
	}
	now := time.Now()

	// Unsolicited off-subnet overlay packet is rejected until probed.
	s.record(overlayPeer, overlayIP, now)
	if len(s.Devices()) != 0 {
		t.Fatalf("unsolicited overlay peer should be ignored: %+v", s.Devices())
	}

	// Once probed, the overlay reply is accepted and tagged as vpn.
	s.probeTargets[overlayIP] = now
	s.record(overlayPeer, overlayIP, now)
	peers := s.Devices()
	if len(peers) != 1 || peers[0].Address != "100.88.1.2:48731" || peers[0].Link != string(netinfo.Overlay) {
		t.Fatalf("unexpected probed overlay peer: %+v", peers)
	}

	// Direct LAN announcement for the same host immediately supersedes overlay.
	s.record(lanPeer, lanIP, now.Add(500*time.Millisecond))
	peers = s.Devices()
	if len(peers) != 1 || peers[0].Address != "192.168.10.15:48731" || peers[0].Link != string(netinfo.WiFi) {
		t.Fatalf("direct LAN should replace overlay for same peer ID: %+v", peers)
	}

	// Subsequent overlay packet within sticky window must NOT overwrite fresh LAN.
	s.record(overlayPeer, overlayIP, now.Add(2*time.Second))
	peers = s.Devices()
	if len(peers) != 1 || peers[0].Address != "192.168.10.15:48731" {
		t.Fatalf("overlay overwrote fresh direct LAN peer: %+v", peers)
	}

	// Once direct LAN goes silent past lanStickyAge, overlay seamlessly takes over.
	s.record(overlayPeer, overlayIP, now.Add(lanStickyAge+time.Second))
	peers = s.Devices()
	if len(peers) != 1 || peers[0].Address != "100.88.1.2:48731" || peers[0].Link != string(netinfo.Overlay) {
		t.Fatalf("overlay should take over after LAN goes silent: %+v", peers)
	}
}

func TestParseTailscaleStatusJSON(t *testing.T) {
	raw := []byte(`{
		"BackendState": "Running",
		"Self": {"TailscaleIPs": ["100.64.0.1", "fd7a:115c:a1e0::1"]},
		"Peer": {
			"online-mac": {"Online": true, "TailscaleIPs": ["100.64.0.2", "fd7a:115c:a1e0::2"]},
			"offline-pc": {"Online": false, "TailscaleIPs": ["100.64.0.3"]},
			"self-dup": {"Online": true, "TailscaleIPs": ["100.64.0.1"]},
			"non-cgnat": {"Online": true, "TailscaleIPs": ["203.0.113.5"]}
		}
	}`)
	ips := parseTailscaleStatusJSON(raw)
	if len(ips) != 1 || ips[0] != netip.MustParseAddr("100.64.0.2") {
		t.Fatalf("parseTailscaleStatusJSON = %v, want [100.64.0.2]", ips)
	}
}

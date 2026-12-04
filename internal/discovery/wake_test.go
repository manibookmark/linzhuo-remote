package discovery

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestWakeMagicPacket(t *testing.T) {
	for _, value := range []string{"02:11:22:33:44:55", "02-11-22-33-44-55", "021122334455"} {
		mac, err := parseWakeMAC(value)
		if err != nil {
			t.Fatal(err)
		}
		packet := magicPacket(mac)
		want := append(bytes.Repeat([]byte{0xff}, 6), bytes.Repeat(mac, 16)...)
		if len(packet) != 102 || !bytes.Equal(packet[:], want) {
			t.Fatalf("incorrect magic packet: %x", packet)
		}
	}
	for _, value := range []string{"", "ff:ff:ff:ff:ff:ff", "00:00:00:00:00:00", "01:11:22:33:44:55", "02:11:22:33:44:55:66:77"} {
		if _, err := parseWakeMAC(value); !errors.Is(err, ErrWakeMAC) {
			t.Errorf("parseWakeMAC(%q) error = %v", value, err)
		}
	}
}

func TestWakeSubnetSelection(t *testing.T) {
	var attached []subnet
	for _, value := range []string{"192.168.0.1/16", "192.168.10.2/24", "10.4.0.3/24"} {
		prefix := netip.MustParsePrefix(value)
		attached = append(attached, subnet{local: prefix.Addr(), network: prefix.Masked(), broadcast: broadcastAddress(prefix)})
	}
	for _, value := range []string{"192.168.10.42", "192.168.10.42:49152"} {
		address, err := wakeAddress(value)
		if err != nil {
			t.Fatal(err)
		}
		networks, err := wakeSubnets(address, attached)
		if err != nil || len(networks) != 1 || networks[0].local != netip.MustParseAddr("192.168.10.2") || networks[0].broadcast != netip.MustParseAddr("192.168.10.255") {
			t.Fatalf("target %q networks = %v, error = %v", value, networks, err)
		}
	}
	if networks, err := wakeSubnets(netip.Addr{}, attached); err != nil || len(networks) != len(attached) {
		t.Fatalf("manual wake networks = %v, error = %v", networks, err)
	}
	if _, err := wakeSubnets(netip.Addr{}, nil); !errors.Is(err, ErrWakeNetwork) {
		t.Fatalf("empty network error = %v", err)
	}
	for _, value := range []string{"10.8.0.25", "192.168.10.0", "192.168.10.255"} {
		if _, err := wakeSubnets(netip.MustParseAddr(value), attached); !errors.Is(err, ErrWakeAddress) {
			t.Errorf("wakeSubnets(%q) error = %v", value, err)
		}
	}
	for _, value := range []string{"8.8.8.8", "127.0.0.1", "255.255.255.255", "localhost", "10.4.0.4:0"} {
		if _, err := wakeAddress(value); !errors.Is(err, ErrWakeAddress) {
			t.Errorf("wakeAddress(%q) error = %v", value, err)
		}
	}
}

func TestWakeSocketWritesToSelectedDestination(t *testing.T) {
	loop := netip.MustParseAddr("127.0.0.1")
	listener, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IP(loop.AsSlice())})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	port := listener.LocalAddr().(*net.UDPAddr).AddrPort().Port()
	if err := listener.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	packet := magicPacket(net.HardwareAddr{2, 0, 0, 0, 0, 1})
	if err := broadcast(subnet{local: loop, broadcast: loop}, port, packet[:]); err != nil {
		t.Fatal(err)
	}
	var received [128]byte
	n, source, err := listener.ReadFromUDPAddrPort(received[:])
	if err != nil || source.Addr().Unmap() != loop || !bytes.Equal(received[:n], packet[:]) {
		t.Fatalf("loopback packet from %v: size = %d, error = %v", source, n, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Wake(ctx, "02:11:22:33:44:55", ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled wake error = %v", err)
	}
}

func TestAnnouncementOptionalMAC(t *testing.T) {
	message := announcement{Protocol: protocol, Version: version, Name: "peer", Fingerprint: strings.Repeat("a", 64), Port: 49152}
	for _, test := range []struct{ advertised, exposed string }{
		{"02-AB-22-33-44-55", "02:ab:22:33:44:55"},
		{"01:aa:22:33:44:55", ""},
		{"", ""},
	} {
		message.MAC = test.advertised
		packet, err := json.Marshal(message)
		if err != nil {
			t.Fatal(err)
		}
		peer, ok := decode(packet, netip.MustParseAddr("192.168.10.42"), "")
		if !ok || peer.MAC != test.exposed || peer.Address != "192.168.10.42:49152" {
			t.Fatalf("advertised %q: peer = %+v, valid = %v", test.advertised, peer, ok)
		}
	}
}

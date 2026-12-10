package host

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"

	"lanremote/internal/pairing"
)

func TestDualStackICECandidatesUseSharedPort(t *testing.T) {
	listeners, err := listenNetworks(Options{Listen: netip.MustParseAddrPort("127.0.0.1:0")})
	if err != nil {
		t.Fatal(err)
	}
	defer listeners.Close()
	port := listeners.primary.local.Port()
	if _, err := listeners.add(netip.AddrPortFrom(netip.IPv6Loopback(), port), netip.Prefix{}); err != nil {
		t.Skipf("IPv6 same-port listener unavailable: %v", err)
	}
	settings := webrtc.SettingEngine{}
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4, webrtc.NetworkTypeUDP6})
	settings.SetIncludeLoopbackCandidate(true)
	settings.SetICEUDPMux(listeners)
	api := webrtc.NewAPI(webrtc.WithSettingEngine(settings))
	peer, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	if _, err := peer.CreateDataChannel("probe", nil); err != nil {
		t.Fatal(err)
	}
	offer, err := peer.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := webrtc.GatheringCompletePromise(peer)
	if err := peer.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	select {
	case <-time.After(5 * time.Second):
		t.Fatal("tried to gather dual-stack ICE candidates for five seconds")
	case <-gathered:
	}
	description := peer.LocalDescription().SDP
	for _, address := range []netip.Addr{netip.MustParseAddr("127.0.0.1"), netip.IPv6Loopback()} {
		found := false
		for _, line := range strings.Split(description, "\r\n") {
			if strings.HasPrefix(line, "a=candidate:") {
				fields := strings.Fields(line)
				if len(fields) >= 8 && fields[4] == address.String() && fields[5] == strconv.Itoa(int(port)) && fields[7] == "host" {
					found = true
				}
			}
		}
		if !found {
			t.Errorf("missing host ICE candidate for %s", netip.AddrPortFrom(address, port))
		}
	}
}

func TestPeerAdmissionAppliesToHTTPSAndICE(t *testing.T) {
	ap := netip.MustParseAddrPort("192.168.7.10:48731")
	subnet := func() netip.Prefix { return netip.MustParsePrefix("192.168.7.0/24") }
	for _, test := range []struct {
		scope   pairing.NetworkScope
		cidrs   []netip.Prefix
		address string
		allowed bool
	}{
		{pairing.ScopePrivate, nil, "192.168.7.20", true},
		{pairing.ScopePrivate, nil, "100.95.14.2", true},
		{pairing.ScopePrivate, nil, "fd00::100", true},
		{pairing.ScopePrivate, nil, "2001:db8::100", false},
		{pairing.ScopePrivate, nil, "127.0.0.1", false},
		{pairing.ScopeLAN, nil, "::ffff:192.168.7.20", true},
		{pairing.ScopeLAN, nil, "192.168.8.20", false},
		{pairing.ScopeLAN, nil, "100.95.14.2", false},
		{pairing.ScopeCustom, []netip.Prefix{netip.MustParsePrefix("10.8.0.0/24")}, "::ffff:10.8.0.14", true},
		{pairing.ScopeCustom, []netip.Prefix{netip.MustParsePrefix("100.64.0.0/10")}, "100.95.14.2", true},
		{pairing.ScopeCustom, []netip.Prefix{netip.MustParsePrefix("10.8.0.0/24")}, "192.168.7.20", false},
		{pairing.ScopeCustom, []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}, "192.0.2.14", false},
	} {
		t.Run(string(test.scope)+"/"+test.address, func(t *testing.T) {
			listeners := networkListeners{options: Options{NetworkScope: test.scope, AllowedCIDRs: test.cidrs}}
			admit := listeners.admission(ap.Addr(), subnet)
			binding := &networkBinding{local: ap, allows: admit}
			binding.ready.Store(true)
			listeners.bindings = map[netip.AddrPort]*networkBinding{ap: binding}
			remote := netip.MustParseAddr(test.address)
			if got := listeners.allowsPeer(remote.AsSlice()); got != test.allowed {
				t.Fatalf("ICE allow(%s)=%v, want %v", remote, got, test.allowed)
			}
			req := httptest.NewRequest(http.MethodPost, "/connect", nil)
			req.RemoteAddr = netip.AddrPortFrom(remote, 50000).String()
			req = req.WithContext(context.WithValue(req.Context(), http.LocalAddrContextKey, net.TCPAddrFromAddrPort(ap)))
			response := httptest.NewRecorder()
			listeners.requirePeer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if src, ok := localRequester(w, r); !ok || src != remote.Unmap() {
					t.Fatalf("admitted HTTP peer=%v, %v", src, ok)
				}
				w.WriteHeader(http.StatusNoContent)
			})).ServeHTTP(response, req)
			want := http.StatusForbidden
			if test.allowed {
				want = http.StatusNoContent
			}
			if response.Code != want {
				t.Errorf("HTTPS returned %d, want %d", response.Code, want)
			}
		})
	}
}

func TestValidateDesktopNetworkRejectsPublicCIDRs(t *testing.T) {
	if _, err := validateDesktopNetwork(DesktopNetworkSettings{
		Scope: pairing.ScopeCustom,
		CIDRs: []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")},
	}); err == nil {
		t.Fatal("validateDesktopNetwork should reject public CIDR")
	}
	valid, err := validateDesktopNetwork(DesktopNetworkSettings{
		Scope: pairing.ScopeCustom,
		CIDRs: []netip.Prefix{netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("10.8.0.5/24")},
	})
	if err != nil {
		t.Fatalf("unexpected error for private/overlay CIDRs: %v", err)
	}
	if len(valid.CIDRs) != 2 || valid.CIDRs[1] != netip.MustParsePrefix("10.8.0.0/24") {
		t.Fatalf("unexpected normalized CIDRs: %v", valid.CIDRs)
	}
}

func TestServiceModeRespectsSavedNetworkScope(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "network-scope.json")
	want := DesktopNetworkSettings{
		Scope: pairing.ScopeCustom,
		CIDRs: []netip.Prefix{netip.MustParsePrefix("10.8.0.0/24")},
	}
	if err := writeNetworkSettingsFile(path, want, 0o644); err != nil {
		t.Fatal(err)
	}
	got, ok := readNetworkSettingsFile(path)
	if !ok || got.Scope != want.Scope || len(got.CIDRs) != 1 || got.CIDRs[0] != want.CIDRs[0] {
		t.Fatalf("readNetworkSettingsFile = (%+v, %v), want %+v", got, ok, want)
	}

	d := &Desktop{serviceMode: true, network: got}
	scope, cidrs := d.networkSettings()
	if scope != pairing.ScopeCustom || len(cidrs) != 1 || cidrs[0] != want.CIDRs[0] {
		t.Fatalf("serviceMode networkSettings() = (%s, %v), want (%s, %v)", scope, cidrs, want.Scope, want.CIDRs)
	}
}

func TestFilteredPacketConnSkipsDeniedDatagrams(t *testing.T) {
	listener, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := listener.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	blocked, err := net.DialUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 2)}, listener.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Skipf("secondary loopback source unavailable: %v", err)
	}
	defer blocked.Close()
	allowed, err := net.DialUDP("udp4", nil, listener.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer allowed.Close()
	conn := privatePacketConn{PacketConn: listener, udp: listener, allows: func(ip netip.Addr) bool {
		return ip.Unmap() == netip.MustParseAddr("127.0.0.1")
	}}
	if _, err := blocked.Write([]byte("denied")); err != nil {
		t.Fatal(err)
	}
	if _, err := allowed.Write([]byte("allowed")); err != nil {
		t.Fatal(err)
	}
	message := make([]byte, 8)
	n, peer, err := conn.ReadFromAddrPort(message)
	if err != nil || string(message[:n]) != "allowed" {
		t.Fatalf("read %q from %v with error %v", message[:n], peer, err)
	}
	if _, err := conn.WriteToAddrPort([]byte("denied"), blocked.LocalAddr().(*net.UDPAddr).AddrPort()); err == nil {
		t.Fatal("UDP write to a denied peer succeeded")
	}
}

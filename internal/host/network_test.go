package host

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"log"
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

	"lanremote/internal/input"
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

func TestOverlayRequestRequiresApprovalAndSupportsRemember(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	remembered := rememberedDevices(filepath.Join(t.TempDir(), "remembered"))
	clientCert, err := loadDiscoveryCertificate(filepath.Join(t.TempDir(), "client.key"))
	if err != nil {
		t.Fatal(err)
	}

	ready := make(chan pairing.Invite, 1)
	hostReady := make(chan *host, 1)
	stopped := make(chan error, 1)
	go func() {
		stopped <- serve(ctx, Options{
			Listen:      netip.MustParseAddrPort("127.0.0.1:0"),
			approvals:   true,
			remembered:  remembered,
			isDirectLAN: func(netip.Addr, netip.Addr) bool { return false }, // Simulate overlay/routed peer.
		}, &testInput{events: make(chan input.Event, 1), released: make(chan struct{}, 1)}, testVideo, log.New(io.Discard, "", 0), func(invite pairing.Invite, listener *host) {
			hostReady <- listener
			ready <- invite
		})
	}()
	t.Cleanup(func() {
		cancel()
		<-stopped
	})

	invite := <-ready
	h := <-hostReady
	sendRequest := func() (*http.Response, error) {
		body, _ := json.Marshal(struct {
			Name string `json:"name"`
		}{Name: "Overlay-PC"})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+invite.Address.String()+"/request", bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		tlsCfg := invite.TLSConfig()
		tlsCfg.Certificates = []tls.Certificate{*clientCert}
		client := &http.Client{Transport: &http.Transport{TLSClientConfig: tlsCfg}}
		defer client.CloseIdleConnections()
		return client.Do(req)
	}

	// 1. First request from an overlay peer must trigger host approval with CanRemember=true.
	firstResp := make(chan *http.Response, 1)
	firstErr := make(chan error, 1)
	go func() {
		resp, err := sendRequest()
		if err != nil {
			firstErr <- err
			return
		}
		firstResp <- resp
	}()

	var pending *ApprovalRequest
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if pending = h.pendingRequest(); pending != nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if pending == nil {
		t.Fatal("overlay peer /request did not trigger host confirmation popup")
	}
	if !pending.CanRemember || pending.Link == "" {
		t.Fatalf("unexpected overlay approval request: %+v", pending)
	}
	if err := h.approve(pending.ID, true, true); err != nil {
		t.Fatalf("approve+remember failed: %v", err)
	}
	select {
	case err := <-firstErr:
		t.Fatal(err)
	case resp := <-firstResp:
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("first approved overlay /request returned %s", resp.Status)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for first overlay /request response")
	}
	if remembered.count() != 1 {
		t.Fatalf("remembered count = %d, want 1", remembered.count())
	}

	// Expire the first grant so we verify the second request goes through remembered cert check.
	h.mu.Lock()
	h.grant = nil
	h.mu.Unlock()

	// 2. Second request from the same remembered overlay peer connects directly without popup.
	resp, err := sendRequest()
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("remembered overlay /request returned %s", resp.Status)
	}

	// 3. After clearing remembered controllers, rejecting returns HTTP 403.
	if err := remembered.clear(); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	h.grant = nil
	h.mu.Unlock()
	thirdResp := make(chan *http.Response, 1)
	go func() {
		r, _ := sendRequest()
		thirdResp <- r
	}()
	deadline = time.Now().Add(4 * time.Second)
	pending = nil
	for time.Now().Before(deadline) {
		if pending = h.pendingRequest(); pending != nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if pending == nil {
		t.Fatal("forgotten overlay peer did not re-trigger approval")
	}
	if err := h.approve(pending.ID, false, false); err != nil {
		t.Fatal(err)
	}
	resp = <-thirdResp
	if resp == nil {
		t.Fatal("nil response after reject")
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("rejected overlay /request returned %s, want 403", resp.Status)
	}
}

package host

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lanremote/internal/pairing"
)

func TestRememberedControllerRequests(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	dir := rememberedDevices(filepath.Join(t.TempDir(), "trusted"))
	h := &host{ctx: ctx, options: Options{confirmRequests: true, remembered: dir}}
	server := httptest.NewUnstartedServer(http.HandlerFunc(h.requestApproval))
	defer func() { cancel(); server.Close() }()
	invite, hostCert, err := pairing.New(server.Listener.Addr().(*net.TCPAddr).AddrPort())
	if err != nil {
		t.Fatal(err)
	}
	h.invite = invite
	server.TLS = &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{hostCert}, ClientAuth: tls.RequestClientCert}
	server.StartTLS()
	cert := func() *tls.Certificate {
		t.Helper()
		c, err := loadDiscoveryCertificate(filepath.Join(t.TempDir(), "identity"))
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	first, different := cert(), cert()
	request := func(c *tls.Certificate) <-chan int {
		t.Helper()
		config := invite.TLSConfig()
		if c != nil {
			config.Certificates = []tls.Certificate{*c}
		}
		client := http.Client{Transport: &http.Transport{TLSClientConfig: config, DisableKeepAlives: true}}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/request", strings.NewReader(`{"name":"Mac"}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		done := make(chan int, 1)
		go func() {
			resp, err := client.Do(req)
			if err != nil {
				done <- 0
				return
			}
			resp.Body.Close()
			done <- resp.StatusCode
		}()
		return done
	}
	prompt := func(reply <-chan int, canRemember bool) string {
		t.Helper()
		for {
			if p := h.pendingRequest(); p != nil {
				if p.CanRemember != canRemember {
					t.Fatalf("wrong remember option: %+v", p)
				}
				return p.ID
			}
			select {
			case code := <-reply:
				t.Fatalf("request ended before local consent: %d", code)
			case <-ctx.Done():
				t.Fatal("local approval missing")
			case <-time.After(5 * time.Millisecond):
			}
		}
	}
	reply := request(nil)
	id := prompt(reply, false)
	if err := h.approve(id, true, true); err == nil {
		t.Fatal("remembered an anonymous client")
	}
	if err := h.approve(id, false, false); err != nil || <-reply != http.StatusForbidden {
		t.Fatal("failed to reject", err)
	}

	reply = request(first)
	id = prompt(reply, true)
	if err := h.approve(id, true, false); err != nil || <-reply != http.StatusOK || dir.count() != 0 {
		t.Fatal("failed one-time consent", err)
	}
	h.grant = nil // consumed by an earlier connection
	reply = request(first)
	id = prompt(reply, true)
	if err := h.approve(id, true, true); err != nil || <-reply != http.StatusOK || dir.count() != 1 {
		t.Fatal("failed to remember", err)
	}
	h.grant = nil

	// An identical source address and display name with a new public key must prompt.
	reply = request(different)
	id = prompt(reply, true)
	if got := <-request(first); got != http.StatusConflict {
		t.Fatalf("trusted client replaced a pending request: %d", got)
	}
	if err := h.approve(id, false, false); err != nil || <-reply != http.StatusForbidden {
		t.Fatal("did not reject other identity", err)
	}
	h.active = &session{}
	if got := <-request(first); got != http.StatusConflict {
		t.Fatalf("trusted client preempted active session: %d", got)
	}
	h.active = nil
	if got := <-request(first); got != http.StatusOK || h.pendingRequest() != nil {
		t.Fatalf("remembered client did not reconnect: %d", got)
	}
	grant := h.grant
	if grant.token == invite.Token || !h.validGrant(grant.source, grant.token) || h.validGrant(netip.MustParseAddr("127.0.0.2"), grant.token) || time.Until(grant.expires) > grantWindow {
		t.Fatal("remembered controller did not get a limited source-bound grant")
	}
	if err := dir.clear(); err != nil || dir.count() != 0 || h.validGrant(grant.source, grant.token) {
		t.Fatal("forget did not invalidate pending grant", err)
	}
	reply = request(first)
	id = prompt(reply, true)
	if err := h.approve(id, false, false); err != nil || <-reply != http.StatusForbidden {
		t.Fatal("forgotten device was authorized", err)
	}
}

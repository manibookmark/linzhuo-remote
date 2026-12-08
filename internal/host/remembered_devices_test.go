package host

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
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
	h.mu.Lock()
	h.grant = nil // consumed by an earlier connection
	h.mu.Unlock()
	reply = request(first)
	id = prompt(reply, true)
	if err := h.approve(id, true, true); err != nil || <-reply != http.StatusOK || dir.count() != 1 {
		t.Fatal("failed to remember", err)
	}
	h.mu.Lock()
	h.grant = nil
	h.mu.Unlock()

	// An identical source address and display name with a new public key must prompt.
	reply = request(different)
	id = prompt(reply, true)
	if got := <-request(first); got != http.StatusConflict {
		t.Fatalf("trusted client replaced a pending request: %d", got)
	}
	if err := h.approve(id, false, false); err != nil || <-reply != http.StatusForbidden {
		t.Fatal("did not reject other identity", err)
	}
	h.mu.Lock()
	h.active = &session{}
	h.mu.Unlock()
	if got := <-request(first); got != http.StatusConflict {
		t.Fatalf("trusted client preempted active session: %d", got)
	}
	h.mu.Lock()
	h.active = nil
	h.mu.Unlock()
	if got := <-request(first); got != http.StatusOK || h.pendingRequest() != nil {
		t.Fatalf("remembered client did not reconnect: %d", got)
	}
	h.mu.Lock()
	grant := *h.grant
	limited := grant.token != invite.Token && h.validGrant(grant.source, grant.token) && !h.validGrant(netip.MustParseAddr("127.0.0.2"), grant.token) && time.Until(grant.expires) <= grantWindow
	h.mu.Unlock()
	if !limited {
		t.Fatal("remembered controller did not get a limited source-bound grant")
	}
	if err := dir.clear(); err != nil || dir.count() != 0 {
		t.Fatal("forget did not invalidate pending grant", err)
	}
	h.mu.Lock()
	stillValid := h.validGrant(grant.source, grant.token)
	h.mu.Unlock()
	if stillValid {
		t.Fatal("grant remained usable after forgetting the device")
	}
	reply = request(first)
	id = prompt(reply, true)
	if err := h.approve(id, false, false); err != nil || <-reply != http.StatusForbidden {
		t.Fatal("forgotten device was authorized", err)
	}
}

func TestRememberedDeviceStore(t *testing.T) {
	root := t.TempDir()
	dir := rememberedDevices(filepath.Join(root, "trusted"))
	done := make(chan error, 24)
	for i := range cap(done) {
		go func() {
			// Each caller has only the path; independent instances share no
			// lock or cache and may approve the same fingerprint concurrently.
			done <- rememberedDevices(filepath.Join(root, "trusted")).add(fmt.Sprintf("%064x", i%12))
		}()
	}
	for range cap(done) {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if err := dir.add("../invalid"); err == nil || dir.count() != 12 {
		t.Fatal("concurrent inserts or fingerprint validation failed")
	}
	if err := dir.clear(); err != nil || dir.count() != 0 {
		t.Fatal("failed to clear remembered identities", err)
	}
	if err := dir.clear(); err != nil {
		t.Fatal("clearing twice must be safe", err)
	}
}

func TestRememberFailureAllowsOneTimeConsent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	p := &pendingApproval{
		info: ApprovalRequest{ID: "pending", CanRemember: true}, fingerprint: strings.Repeat("a", 64),
		deadline: time.Now().Add(approvalWait), result: make(chan approvalResult, 1),
	}
	h := &host{ctx: t.Context(), pending: p, options: Options{remembered: rememberedDevices(path)}}
	if err := h.approve("pending", true, true); err == nil || h.grant != nil || h.pending != p {
		t.Fatal("storage error must leave request pending without a grant")
	}
	if err := h.approve("pending", true, false); err != nil || (<-p.result).token == "" {
		t.Fatal("could not allow once after storage failure", err)
	}
}

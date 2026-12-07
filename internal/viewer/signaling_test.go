package viewer

import (
	"crypto/sha256"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"lanremote/internal/pairing"
)

func TestForwardDiagnosesSignalingStage(t *testing.T) {
	check := func(t *testing.T, invite pairing.Invite, want string) {
		t.Helper()
		w := httptest.NewRecorder()
		forward(w, httptest.NewRequest(http.MethodPost, "/api/connect", nil), invite.String(), "/connect", struct{}{})
		var result struct{ Error string }
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if w.Code != http.StatusBadGateway || !strings.Contains(result.Error, want) || strings.Contains(result.Error, invite.Token) {
			t.Fatalf("status=%d message=%q", w.Code, result.Error)
		}
	}
	newInvite := func(t *testing.T, addr net.Addr) pairing.Invite {
		t.Helper()
		invite, _, err := pairing.New(netip.MustParseAddrPort(addr.String()))
		if err != nil {
			t.Fatal(err)
		}
		return invite
	}

	t.Run("TCP refused", func(t *testing.T) {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		invite := newInvite(t, l.Addr())
		l.Close()
		check(t, invite, invite.Address.String()+" 的 TCP 端口")
	})
	t.Run("plain HTTP on TLS port", func(t *testing.T) {
		server := httptest.NewServer(http.NotFoundHandler())
		defer server.Close()
		invite := newInvite(t, server.Listener.Addr())
		check(t, invite, invite.Address.String()+" 的 TCP 端口，TLS 握手未完成")
	})
	t.Run("fingerprint and signal response", func(t *testing.T) {
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			conn.Close()
		}))
		defer server.Close()
		invite := newInvite(t, server.Listener.Addr())
		check(t, invite, pairing.ErrFingerprint.Error())
		invite.Fingerprint = sha256.Sum256(server.Certificate().Raw)
		check(t, invite, invite.Address.String()+" 完成 TLS 握手，未收到信令响应")
	})
}

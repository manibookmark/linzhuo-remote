package diag

import (
	"crypto/sha256"
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lanremote/internal/pairing"
)

func TestSanitizeRedactsSecrets(t *testing.T) {
	raw := `connect lanremote://192.168.10.39:51234/#t=secret123&f=abcd Authorization: Bearer topSecretToken http://127.0.0.1:48733/#desktop=abcDEF123`
	got := Sanitize(raw + " http://localhost/#share=localShareSecret")
	for _, secret := range []string{"secret123", "topSecretToken", "abcDEF123", "localShareSecret"} {
		if strings.Contains(got, secret) {
			t.Fatalf("Sanitize leaked %q in %q", secret, got)
		}
	}
	if !strings.Contains(got, "lanremote://[REDACTED]") || !strings.Contains(got, "Bearer [REDACTED]") || !strings.Contains(got, "#desktop=[REDACTED]") {
		t.Fatalf("unexpected sanitized output: %q", got)
	}
}

func TestFilterLinesSummaryPreservesEventsAcrossTelemetrySpam(t *testing.T) {
	lines := []string{
		`time=17:00:00 msg="=== Linzhuo 0.5.7 启动 ==="`,
		`time=17:00:05 msg="[viewer] connect failed: dial tcp timeout"`,
	}
	for range 100 {
		lines = append(lines, `time=17:01:00 msg="[video-tx] fps=60 kbps=1000"`)
	}
	lines = append(lines, `time=17:05:00 msg="[mic] 已开启远端语音输入"`)

	summary := FilterLines(lines, "summary", 50)
	joined := strings.Join(summary, "\n")
	if !strings.Contains(joined, "connect failed") {
		t.Fatal("summary dropped non-telemetry error line behind telemetry spam")
	}
	if !strings.Contains(joined, "[mic] 已开启远端语音输入") {
		t.Fatal("summary dropped trailing event line")
	}
	if len(summary) != 3+tailTelemetry {
		t.Fatalf("summary length = %d, want %d", len(summary), 3+tailTelemetry)
	}

	raw := FilterLines(lines, "raw", 10)
	if len(raw) != 10 {
		t.Fatalf("raw length = %d, want 10", len(raw))
	}
}

func TestFetchPeerLogsReportsUnavailableEndpoint(t *testing.T) {
	server := httptest.NewUnstartedServer(http.NotFoundHandler())
	server.TLS = &tls.Config{MinVersion: tls.VersionTLS13}
	server.StartTLS()
	t.Cleanup(server.Close)
	peer := pairing.Invite{
		Address:     netip.MustParseAddrPort(server.Listener.Addr().String()),
		Fingerprint: sha256.Sum256(server.Certificate().Raw),
	}
	_, err := FetchPeerLogs(t.Context(), peer, "raw", 10)
	if err == nil || !strings.Contains(err.Error(), "未提供远程日志") ||
		!strings.Contains(err.Error(), "HTTP 404") || strings.Contains(err.Error(), "版本") {
		t.Fatalf("FetchPeerLogs() error = %v, want an unavailable endpoint without a version claim", err)
	}
}

func TestPeersSnapshotRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "peers.json")
	snap := PeersSnapshot{
		OwnerPID:  12345,
		UpdatedAt: time.Now().UTC().Truncate(time.Second),
		Version:   "0.5.7",
		Self:      PeerInfo{ID: "aa", Name: "HostA", Address: "192.168.10.39:50000", Fingerprint: strings.Repeat("a", 64)},
		Peers:     []PeerInfo{{ID: "bb", Name: "HostB", Address: "192.168.10.47:50001", Fingerprint: strings.Repeat("b", 64)}},
	}
	if err := WritePeersSnapshot(path, snap); err != nil {
		t.Fatal(err)
	}
	got, err := ReadPeersSnapshot(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.OwnerPID != 12345 || got.Self.Name != "HostA" || len(got.Peers) != 1 || got.Peers[0].Address != "192.168.10.47:50001" {
		t.Fatalf("unexpected snapshot round-trip: %+v", got)
	}
	// Wrong PID must not remove the file.
	RemovePeersSnapshotIfOwner(path, 99999)
	if _, err := ReadPeersSnapshot(path); err != nil {
		t.Fatal("snapshot removed by non-owner PID")
	}
	RemovePeersSnapshotIfOwner(path, 12345)
	if _, err := ReadPeersSnapshot(path); err == nil {
		t.Fatal("snapshot was not removed by owner PID")
	}
}

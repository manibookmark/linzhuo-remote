package host

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lanremote/internal/capture"
	"lanremote/internal/input"
	"lanremote/internal/pairing"
)

type noopRenameInput struct{}

func (noopRenameInput) Apply(input.Event) error { return nil }
func (noopRenameInput) ReleaseAll()             {}

func TestSanitizeCustomDeviceName(t *testing.T) {
	got, err := SanitizeCustomDeviceName("  客厅主机 \t\n")
	if err != nil || got != "客厅主机" {
		t.Fatalf("SanitizeCustomDeviceName = (%q, %v), want (%q, nil)", got, err, "客厅主机")
	}
	got, err = SanitizeCustomDeviceName("   ")
	if err != nil || got != "" {
		t.Fatalf("empty reset = (%q, %v), want (\"\", nil)", got, err)
	}
	if _, err := SanitizeCustomDeviceName(strings.Repeat("a", 65)); err == nil {
		t.Fatal("expected error for 65-rune name")
	}
	if _, err := SanitizeCustomDeviceName(strings.Repeat("中", 45)); err == nil {
		t.Fatal("expected error for >128 UTF-8 byte name")
	}
}

func TestDeviceNameFileRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := writeDeviceNameFile(path, "二号渲染机", 0o600); err != nil {
		t.Fatalf("writeDeviceNameFile: %v", err)
	}
	if got := readDeviceNameFile(path); got != "二号渲染机" {
		t.Fatalf("readDeviceNameFile = %q, want 二号渲染机", got)
	}
	if err := writeDeviceNameFile(path, "", 0o600); err != nil {
		t.Fatalf("clear writeDeviceNameFile: %v", err)
	}
	if got := readDeviceNameFile(path); got != "" {
		t.Fatalf("after clear readDeviceNameFile = %q, want empty", got)
	}
}

func TestHostRenameEndpointAuthAndLiveUpdate(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var applied string
	ready := make(chan pairing.Invite, 1)
	var hRef *host
	done := make(chan error, 1)
	go func() {
		done <- serve(ctx, Options{
			Listen:     netip.MustParseAddrPort("127.0.0.1:0"),
			approvals:  true,
			deviceName: "OldName",
			onRename: func(custom string) string {
				applied = custom
				eff := effectiveDeviceName(custom, "DefaultPC")
				if hRef != nil {
					hRef.setDeviceName(eff)
				}
				return eff
			},
		}, noopRenameInput{}, func(ctx context.Context, _ capture.Config, _ func([]byte) error) error {
			<-ctx.Done()
			return ctx.Err()
		}, nil, func(inv pairing.Invite, h *host) {
			hRef = h
			ready <- inv
		})
	}()

	var inv pairing.Invite
	select {
	case inv = <-ready:
	case err := <-done:
		t.Fatalf("serve exited early: %v", err)
	case <-ctx.Done():
		t.Fatal("timed out waiting for host")
	}

	// Reject without bearer token.
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: inv.TLSConfig()}}
	reqNoAuth, _ := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+inv.Address.String()+"/rename", bytes.NewBufferString(`{"name":"NewName"}`))
	reqNoAuth.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(reqNoAuth)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated /rename status = %d, want 401", resp.StatusCode)
	}

	// Succeed with valid bearer token from loopback.
	if err := forwardServiceRename(ctx, inv.String(), "书房工作站"); err != nil {
		t.Fatalf("forwardServiceRename: %v", err)
	}
	if applied != "书房工作站" {
		t.Fatalf("applied = %q, want 书房工作站", applied)
	}
	if got := hRef.currentDeviceName(); got != "书房工作站" {
		t.Fatalf("currentDeviceName = %q, want 书房工作站", got)
	}

	// Verify /logs immediately reports the new name.
	reqLogs, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+inv.Address.String()+"/logs?mode=summary&lines=5", nil)
	reqLogs.Header.Set("Authorization", "Bearer "+inv.Token)
	respLogs, err := client.Do(reqLogs)
	if err != nil {
		t.Fatal(err)
	}
	defer respLogs.Body.Close()
	var rep struct {
		Device string `json:"device"`
	}
	if err := json.NewDecoder(respLogs.Body).Decode(&rep); err != nil {
		t.Fatal(err)
	}
	if rep.Device != "书房工作站" {
		t.Fatalf("/logs device = %q, want 书房工作站", rep.Device)
	}

	cancel()
	<-done
}

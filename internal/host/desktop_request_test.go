package host

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"lanremote/internal/input"
	"lanremote/internal/pairing"
)

func TestRequireInviteRequestAndOwnerFallback(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	ready := make(chan pairing.Invite, 1)
	stopped := make(chan error, 1)
	device := &testInput{events: make(chan input.Event, 4), released: make(chan struct{}, 1)}
	options := Options{
		Listen:        netip.MustParseAddrPort("127.0.0.1:0"),
		approvals:     true,
		requireInvite: true,
		routing:       func() func() { return func() {} },
	}
	go func() {
		stopped <- serve(ctx, options, device, testVideo, log.New(io.Discard, "", 0), func(invite pairing.Invite, _ *host) {
			ready <- invite
		})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-stopped:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(4 * time.Second):
			t.Error("host did not shut down")
		}
	})

	var invite pairing.Invite
	select {
	case invite = <-ready:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	discovered := invite
	discovered.Token = ""
	_, err := requestConnection(ctx, discovered, "Test Mac")
	if err == nil {
		t.Fatal("expected requireInvite host to reject /request")
	}
	var statusErr *requestStatusError
	if !errors.As(err, &statusErr) {
		t.Fatalf("expected *requestStatusError, got %T: %v", err, err)
	}
	if statusErr.status != http.StatusForbidden || !statusErr.requireInvite || !statusErr.canFallbackToOwnerInvite() {
		t.Fatalf("unexpected statusErr: %+v", statusErr)
	}
	if !strings.Contains(statusErr.Error(), "配对链接") {
		t.Fatalf("expected pairing-link guidance, got %q", statusErr.Error())
	}

	// Verify explicit user rejection (403 without requireInvite) does NOT fallback,
	// while legacy v1.0.7 service 404 DOES allow fallback.
	if (&requestStatusError{status: http.StatusForbidden}).canFallbackToOwnerInvite() {
		t.Fatal("explicit 403 rejection must not fallback to saved owner invite")
	}
	if !(&requestStatusError{status: http.StatusNotFound}).canFallbackToOwnerInvite() {
		t.Fatal("legacy 404 service response must allow saved owner invite fallback")
	}

	// Verify savedOwnerInvite matches fingerprint and updates to freshly discovered address.
	desktop := &Desktop{}
	if _, ok := desktop.savedOwnerInvite(invite.Fingerprint, invite.Address); ok {
		t.Fatal("unexpected saved owner invite before RememberOwnerInvite")
	}
	oldAddr := netip.MustParseAddrPort("192.168.0.105:48731")
	oldInvite := invite
	oldInvite.Address = oldAddr
	if _, err := desktop.RememberOwnerInvite(oldInvite.String()); err != nil {
		t.Fatal(err)
	}
	newAddr := netip.MustParseAddrPort("192.168.0.101:48731")
	gotRaw, ok := desktop.savedOwnerInvite(invite.Fingerprint, newAddr)
	if !ok {
		t.Fatal("expected savedOwnerInvite to hit stored invite")
	}
	got, err := pairing.Parse(gotRaw)
	if err != nil {
		t.Fatal(err)
	}
	if got.Address != newAddr || got.Token != invite.Token || got.Fingerprint != invite.Fingerprint {
		t.Fatalf("savedOwnerInvite = %+v, want addr=%s token=%s", got, newAddr, invite.Token)
	}
}

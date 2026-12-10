package pairing

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"math/big"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRetargetInviteRetainsPin(t *testing.T) {
	original, _, err := New(netip.MustParseAddrPort("192.168.1.20:48731"))
	if err != nil {
		t.Fatal(err)
	}
	for _, endpoint := range []string{
		"100.64.1.20:48731",
		"[fd00::20]:48731",
		"[fe80::20%25]:48731",
		"mac.example.ts.net:48731",
	} {
		t.Run(endpoint, func(t *testing.T) {
			updated, err := original.WithEndpoint(endpoint)
			if err != nil {
				t.Fatal(err)
			}
			invite, err := Parse(updated.String())
			if err != nil {
				t.Fatal(err)
			}
			if invite.endpoint() != endpoint || invite.Token != original.Token || invite.Fingerprint != original.Fingerprint {
				t.Fatalf("retargeted invite lost its endpoint, token, or pin")
			}
		})
	}
	for _, endpoint := range []string{"203.0.113.1:48731", "[2001:db8::1]:48731", "[fe80::20]:48731", "mac.local:0"} {
		if _, err := original.WithEndpoint(endpoint); err == nil {
			t.Errorf("accepted invalid endpoint %s", endpoint)
		}
	}
	loopbackName, err := original.WithEndpoint("localhost:48731")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := loopbackName.Resolve(context.Background()); err == nil {
		t.Fatal("DNS lookups should not pick a loopback endpoint")
	}
}

func TestPersistedIdentitySurvivesAddressChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "host-identity.pem")
	first, _, err := LoadIdentity(netip.MustParseAddrPort("192.168.1.20:48731"), path)
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := LoadIdentity(netip.MustParseAddrPort("100.64.1.20:48731"), path)
	if err != nil {
		t.Fatal(err)
	}
	if first.Fingerprint != second.Fingerprint || first.Token == second.Token {
		t.Fatal("host pin must persist and token must rotate when sharing starts again")
	}
}

func TestPersistedIdentityRotatesWhenExpired(t *testing.T) {
	path := filepath.Join(t.TempDir(), "host-identity.pem")
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		NotBefore:    now.Add(-48 * time.Hour),
		NotAfter:     now.Add(-24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	if err := saveIdentity(path, tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, true); err != nil {
		t.Fatal(err)
	}
	rotated, _, err := LoadIdentity(netip.MustParseAddrPort("192.168.1.20:48731"), path)
	if err != nil {
		t.Fatalf("expired identity should auto-rotate, got err: %v", err)
	}
	again, _, err := LoadIdentity(netip.MustParseAddrPort("192.168.1.20:48731"), path)
	if err != nil {
		t.Fatal(err)
	}
	if rotated.Fingerprint != again.Fingerprint {
		t.Fatal("rotated identity should persist across reloads")
	}
}

func TestParseCIDRsEnforcesPrivateBoundaryAndLimit(t *testing.T) {
	valid, err := ParseCIDRs("10.8.0.0/24, 100.64.0.0/10\nfd00::/8 10.8.0.0/24")
	if err != nil {
		t.Fatalf("unexpected error for valid private CIDRs: %v", err)
	}
	if len(valid) != 3 {
		t.Fatalf("expected 3 deduplicated CIDRs, got %d (%v)", len(valid), valid)
	}

	for _, bad := range []string{
		"0.0.0.0/0",
		"8.8.8.0/24",
		"100.0.0.0/9",
		"192.0.2.0/24",
		"2001:db8::/32",
		"::/0",
		"not-a-cidr",
	} {
		if _, err := ParseCIDRs(bad); err == nil {
			t.Errorf("ParseCIDRs(%q) should fail", bad)
		}
	}

	// Enforce unified 32-CIDR maximum.
	var many []string
	for i := 0; i < MaxAllowedCIDRs+1; i++ {
		many = append(many, fmt.Sprintf("10.%d.0.0/24", i))
	}
	if _, err := ParseCIDRs(strings.Join(many, ",")); err == nil {
		t.Fatalf("expected error when exceeding %d CIDRs", MaxAllowedCIDRs)
	}

	// IsAllowedPeer must never admit a public IP even if passed an unvalidated prefix.
	publicPrefix := []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}
	if IsAllowedPeer(netip.MustParseAddr("192.0.2.14"), publicPrefix) {
		t.Fatal("IsAllowedPeer must reject public IPv4 even with custom CIDR")
	}
	privatePrefix := []netip.Prefix{netip.MustParsePrefix("10.8.0.0/24")}
	if !IsAllowedPeer(netip.MustParseAddr("::ffff:10.8.0.14"), privatePrefix) {
		t.Fatal("IsAllowedPeer should admit IPv4-mapped address matching private CIDR")
	}
	if IsAllowedPeer(netip.MustParseAddr("192.168.7.20"), privatePrefix) {
		t.Fatal("IsAllowedPeer should reject private address outside custom CIDR")
	}
}

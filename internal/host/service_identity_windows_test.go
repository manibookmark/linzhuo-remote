package host

import (
	"bytes"
	"crypto"
	"crypto/x509"
	"net/netip"
	"testing"
)

func TestServicePairingAcrossRestarts(t *testing.T) {
	addr := netip.MustParseAddrPort("192.168.1.9:48731")
	var stored []byte
	save := func(raw []byte) error { stored = raw; return nil }
	original, _, err := loadServiceIdentity(addr, "owner-1", nil, save)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(stored, []byte(original.Token)) {
		t.Fatal("unprotected token")
	}
	restarted, cert, err := loadServiceIdentity(addr, "owner-1", stored, save)
	if err != nil || original != restarted {
		t.Fatal("restart lost trusted invite", err)
	}
	pub := cert.PrivateKey.(crypto.Signer).Public()
	key, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil || !bytes.Equal(cert.Leaf.RawSubjectPublicKeyInfo, key) {
		t.Fatal("restored private key does not match pinned certificate", err)
	}
	changed, _, err := loadServiceIdentity(addr, "owner-2", stored, save)
	if err != nil || changed.Token == original.Token || changed.Fingerprint == original.Fingerprint {
		t.Fatal("ownership transfer must rotate credentials", err)
	}
	stored[len(stored)-1] ^= 1
	if _, _, err = loadServiceIdentity(addr, "owner-2", stored, save); err == nil {
		t.Fatal("DPAPI accepted modified identity")
	}
}

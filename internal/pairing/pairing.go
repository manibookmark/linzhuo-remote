package pairing

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"math/big"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

type Invite struct {
	Address     netip.AddrPort
	Token       string
	Fingerprint [sha256.Size]byte
	hostname    string
	port        uint16
}

var ErrFingerprint = errors.New("被控端证书与配对链接不符，请从被控端重新复制链接")

func New(address netip.AddrPort) (Invite, tls.Certificate, error) {
	cert, err := newCertificate(address, 1)
	if err != nil {
		return Invite{}, tls.Certificate{}, err
	}
	invite, err := newInvite(address, cert)
	return invite, cert, err
}

func newCertificate(address netip.AddrPort, years int) (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return tls.Certificate{}, err
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: serial.Add(serial, big.NewInt(1)),
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.AddDate(years, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.IP(address.Addr().AsSlice())},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}

func newInvite(address netip.AddrPort, cert tls.Certificate) (Invite, error) {
	token := make([]byte, 32)
	if _, err := rand.Read(token); err != nil {
		return Invite{}, err
	}
	return Invite{Address: address, Token: base64.RawURLEncoding.EncodeToString(token), Fingerprint: sha256.Sum256(cert.Certificate[0])}, nil
}

func (i Invite) String() string {
	query := url.Values{"fp": {hex.EncodeToString(i.Fingerprint[:])}, "token": {i.Token}}
	return (&url.URL{Scheme: "lanremote", Host: i.endpoint(), RawQuery: query.Encode()}).String()
}

func Parse(raw string) (Invite, error) {
	var invite Invite
	malformed := errors.New("配对链接无效，请完整复制被控端显示的链接")
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Scheme != "lanremote" || parsed.User != nil || parsed.Path != "" || parsed.Fragment != "" {
		return invite, malformed
	}
	invite, err = invite.WithEndpoint(parsed.Host)
	if err != nil {
		return invite, err
	}
	query, err := url.ParseQuery(parsed.RawQuery)
	if err != nil || len(query) != 2 || len(query["fp"]) != 1 || len(query["token"]) != 1 {
		return invite, malformed
	}
	fingerprint, err := hex.DecodeString(query.Get("fp"))
	if err != nil || len(fingerprint) != len(invite.Fingerprint) {
		return invite, malformed
	}
	token := query.Get("token")
	decoded, err := base64.RawURLEncoding.Strict().DecodeString(token)
	if err != nil || len(decoded) != 32 {
		return invite, malformed
	}
	invite.Token = token
	copy(invite.Fingerprint[:], fingerprint)
	return invite, nil
}

func (i Invite) TLSConfig() *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS13,
		// Invitations carry the exact certificate fingerprint through the pairing channel.
		// Do not send the bearer token until this pinned handshake has succeeded.
		InsecureSkipVerify: true,
		VerifyConnection: func(state tls.ConnectionState) error {
			if len(state.PeerCertificates) == 1 {
				cert := state.PeerCertificates[0]
				fingerprint := sha256.Sum256(cert.Raw)
				now := time.Now()
				if subtle.ConstantTimeCompare(i.Fingerprint[:], fingerprint[:]) == 1 &&
					!now.Before(cert.NotBefore) && !now.After(cert.NotAfter) {
					return nil
				}
			}
			return ErrFingerprint
		},
	}
}

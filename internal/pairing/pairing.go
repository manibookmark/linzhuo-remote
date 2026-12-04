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
}

var ErrFingerprint = errors.New("被控端证书与配对链接不符，请从被控端重新复制链接")

func New(address netip.AddrPort) (Invite, tls.Certificate, error) {
	var invite Invite
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return invite, tls.Certificate{}, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return invite, tls.Certificate{}, err
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: serial.Add(serial, big.NewInt(1)),
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.AddDate(1, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.IP(address.Addr().AsSlice())},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return invite, tls.Certificate{}, err
	}
	token := make([]byte, 32)
	if _, err := rand.Read(token); err != nil {
		return invite, tls.Certificate{}, err
	}
	invite = Invite{Address: address, Token: base64.RawURLEncoding.EncodeToString(token), Fingerprint: sha256.Sum256(der)}
	return invite, tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}

func (i Invite) String() string {
	query := url.Values{"fp": {hex.EncodeToString(i.Fingerprint[:])}, "token": {i.Token}}
	return (&url.URL{Scheme: "lanremote", Host: i.Address.String(), RawQuery: query.Encode()}).String()
}

func Parse(raw string) (Invite, error) {
	var invite Invite
	malformed := errors.New("配对链接无效，请完整复制被控端显示的链接")
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Scheme != "lanremote" || parsed.User != nil || parsed.Path != "" || parsed.Fragment != "" {
		return invite, malformed
	}
	address, err := netip.ParseAddrPort(parsed.Host)
	if err != nil || address.Port() == 0 || !IsLocal(address.Addr()) {
		return invite, errors.New("配对链接需要包含有效的局域网 IPv4 地址和端口")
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
	invite.Address = address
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

func IsLocal(ip netip.Addr) bool {
	return ip.Is4() && (ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast())
}

package pairing

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"time"
)

var errIdentityExpired = errors.New("本机配对证书不在有效期内")

// LoadIdentity keeps the host certificate independent of the listener's
// address. The invitation's authorization token is freshly issued each start.
// If an existing certificate has expired, it is automatically rotated in place.
func LoadIdentity(address netip.AddrPort, path string) (Invite, tls.Certificate, error) {
	read := func() (tls.Certificate, error) {
		data, err := os.ReadFile(path)
		if err != nil {
			return tls.Certificate{}, err
		}
		cert, err := tls.X509KeyPair(data, data)
		if err != nil {
			return tls.Certificate{}, err
		}
		leaf, err := x509.ParseCertificate(cert.Certificate[0])
		if err != nil {
			return tls.Certificate{}, err
		}
		if now := time.Now(); now.Before(leaf.NotBefore) || now.After(leaf.NotAfter) {
			return tls.Certificate{}, errIdentityExpired
		}
		return cert, nil
	}
	cert, err := read()
	if errors.Is(err, os.ErrNotExist) {
		cert, err = newCertificate(address, 10)
		if err == nil {
			err = saveIdentity(path, cert, false)
		}
		if errors.Is(err, os.ErrExist) {
			cert, err = read()
		}
	} else if errors.Is(err, errIdentityExpired) {
		cert, err = newCertificate(address, 10)
		if err == nil {
			err = saveIdentity(path, cert, true)
		}
	}
	if err != nil {
		return Invite{}, tls.Certificate{}, err
	}
	invite, err := newInvite(address, cert)
	return invite, cert, err
}

func saveIdentity(path string, cert tls.Certificate, replace bool) error {
	key, err := x509.MarshalPKCS8PrivateKey(cert.PrivateKey)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".host-identity-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	err = pem.Encode(file, &pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]})
	if err == nil {
		err = pem.Encode(file, &pem.Block{Type: "PRIVATE KEY", Bytes: key})
	}
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if replace {
		return os.Rename(file.Name(), path)
	}
	// Publish the complete identity without overwriting a concurrent starter.
	return os.Link(file.Name(), path)
}

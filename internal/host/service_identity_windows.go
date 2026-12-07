package host

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"lanremote/internal/pairing"
)

// Only the LocalSystem agent can unwrap the certificate key. The owner GUI
// receives just the invite through the separately access-controlled status key.
type serviceIdentity struct {
	Owner       string
	Token       string
	Certificate []byte
	PrivateKey  []byte
}

const identityValue = "DPAPIServiceIdentity"

func getServicePairing(address netip.AddrPort) (pairing.Invite, tls.Certificate, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return pairing.Invite{}, tls.Certificate{}, err
	}
	if !user.User.Sid.IsWellKnown(windows.WinLocalSystemSid) {
		return pairing.Invite{}, tls.Certificate{}, errors.New("须由 Windows 系统服务加载无人值守配对信息")
	}
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, serviceKeyPath, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return pairing.Invite{}, tls.Certificate{}, err
	}
	defer k.Close()
	owner, err := pairingOwnerSID(k)
	if err != nil {
		return pairing.Invite{}, tls.Certificate{}, err
	}
	stored, _, err := k.GetBinaryValue(identityValue)
	if err != nil && !errors.Is(err, registry.ErrNotExist) {
		return pairing.Invite{}, tls.Certificate{}, err
	}
	return loadServiceIdentity(address, owner, stored, func(sealed []byte) error { return k.SetBinaryValue(identityValue, sealed) })
}

func loadServiceIdentity(address netip.AddrPort, owner string, stored []byte, save func([]byte) error) (pairing.Invite, tls.Certificate, error) {
	var invite pairing.Invite
	var cert tls.Certificate
	var identity serviceIdentity
	if len(stored) != 0 {
		raw, err := serviceDPAPI(stored, false)
		if err != nil {
			return invite, cert, fmt.Errorf("无法解密无人值守配对信息：%w", err)
		}
		if err = json.Unmarshal(raw, &identity); err != nil {
			return invite, cert, err
		}
		leaf, err := x509.ParseCertificate(identity.Certificate)
		if err != nil {
			return invite, cert, err
		}
		if identity.Owner == owner && time.Now().Before(leaf.NotAfter) {
			key, err := x509.ParsePKCS8PrivateKey(identity.PrivateKey)
			if err != nil {
				return invite, cert, err
			}
			return pairing.Invite{Address: address, Token: identity.Token, Fingerprint: sha256.Sum256(leaf.Raw)},
				tls.Certificate{Certificate: [][]byte{leaf.Raw}, PrivateKey: key, Leaf: leaf}, nil
		}
	}
	invite, cert, err := pairing.New(address)
	if err != nil {
		return invite, cert, err
	}
	key, err := x509.MarshalPKCS8PrivateKey(cert.PrivateKey)
	if err != nil {
		return pairing.Invite{}, tls.Certificate{}, err
	}
	raw, err := json.Marshal(serviceIdentity{Owner: owner, Token: invite.Token, Certificate: cert.Certificate[0], PrivateKey: key})
	if err != nil {
		return pairing.Invite{}, tls.Certificate{}, err
	}
	sealed, err := serviceDPAPI(raw, true)
	if err == nil {
		err = save(sealed)
	}
	if err != nil {
		return pairing.Invite{}, tls.Certificate{}, err
	}
	return invite, cert, nil
}

func serviceDPAPI(raw []byte, protect bool) ([]byte, error) {
	input := windows.DataBlob{Size: uint32(len(raw)), Data: &raw[0]}
	var out windows.DataBlob
	var err error
	if protect {
		err = windows.CryptProtectData(&input, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	} else {
		err = windows.CryptUnprotectData(&input, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	}
	if err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	return bytes.Clone(unsafe.Slice(out.Data, out.Size)), nil
}

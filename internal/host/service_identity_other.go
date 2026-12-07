//go:build !windows

package host

import (
	"crypto/tls"
	"errors"
	"net/netip"

	"lanremote/internal/pairing"
)

func getServicePairing(netip.AddrPort) (pairing.Invite, tls.Certificate, error) {
	return pairing.Invite{}, tls.Certificate{}, errors.New("无人值守服务只适用于 Windows")
}

package discovery

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
)

const (
	wakePort       = 9
	macBytes       = 6
	wakePacketSize = macBytes + 16*macBytes
)

var (
	// ErrWakeMAC denotes an invalid target hardware address.
	ErrWakeMAC = errors.New("Wake-on-LAN requires a nonzero unicast MAC address")
	// ErrWakeAddress denotes an address outside attached private IPv4 subnets.
	ErrWakeAddress = errors.New("Wake-on-LAN target must be on a directly attached private IPv4 subnet")
	// ErrWakeNetwork denotes that no eligible broadcast interface is available.
	ErrWakeNetwork = errors.New("no private IPv4 broadcast interface for Wake-on-LAN")
)

// Wake sends a Magic Packet to a device on a directly attached LAN. If address
// is supplied, its IPv4 subnet selects the outgoing interface. The port in an
// optional IPv4:port address is only part of the remembered device address.
func Wake(ctx context.Context, mac, address string) error {
	hardware, err := parseWakeMAC(mac)
	if err != nil {
		return err
	}
	target, err := wakeAddress(address)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	networks, err := wakeSubnets(target, localSubnets())
	if err != nil {
		return err
	}
	packet := magicPacket(hardware)
	var sendErrors []error
	sent := false
	for _, network := range networks {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := broadcast(network, wakePort, packet[:]); err != nil {
			sendErrors = append(sendErrors, err)
			continue
		}
		sent = true
	}
	if sent {
		return nil
	}
	return fmt.Errorf("send Wake-on-LAN packet: %w", errors.Join(sendErrors...))
}

func parseWakeMAC(value string) (net.HardwareAddr, error) {
	value = strings.TrimSpace(value)
	if len(value) > 17 {
		return nil, ErrWakeMAC
	}
	var address net.HardwareAddr
	var err error
	if len(value) == macBytes*2 {
		address, err = hex.DecodeString(value)
	} else {
		address, err = net.ParseMAC(value)
	}
	if err != nil || !validWakeMAC(address) {
		return nil, ErrWakeMAC
	}
	return address, nil
}

func validWakeMAC(address net.HardwareAddr) bool {
	return len(address) == macBytes && address[0]&1 == 0 && !bytes.Equal(address, []byte{0, 0, 0, 0, 0, 0})
}

func wakeAddress(value string) (netip.Addr, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return netip.Addr{}, nil
	}
	if len(value) <= len("255.255.255.255:65535") {
		address, err := netip.ParseAddr(value)
		if err != nil {
			endpoint, endpointErr := netip.ParseAddrPort(value)
			if endpointErr == nil && endpoint.Port() != 0 {
				address = endpoint.Addr()
			}
		}
		if privateIPv4(address) {
			return address, nil
		}
	}
	return netip.Addr{}, ErrWakeAddress
}

func wakeSubnets(target netip.Addr, attached []subnet) ([]subnet, error) {
	if len(attached) == 0 {
		return nil, ErrWakeNetwork
	}
	var networks []subnet
	bestPrefix := -1
	for _, network := range attached {
		if target.IsValid() {
			bits := network.network.Bits()
			if bits < bestPrefix || !network.network.Contains(target) {
				continue
			}
			if bits > bestPrefix {
				networks = networks[:0]
				bestPrefix = bits
			}
			if !addressOnSubnet(target, network) {
				continue
			}
		}
		networks = append(networks, network)
	}
	if len(networks) == 0 {
		return nil, ErrWakeAddress
	}
	return networks, nil
}

func magicPacket(address net.HardwareAddr) [wakePacketSize]byte {
	var packet [wakePacketSize]byte
	for i := range macBytes {
		packet[i] = 0xff
	}
	for offset := macBytes; offset < len(packet); offset += macBytes {
		copy(packet[offset:], address)
	}
	return packet
}

// Package discovery announces listening LAN Remote hosts over IPv4 broadcast.
package discovery

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	// Port carries discovery announcements only.
	Port = 48732

	protocol      = "lanremote"
	version       = 1
	interval      = 2 * time.Second
	expiry        = 14 * time.Second
	maxPacketSize = 768
	maxNameRunes  = 64
	maxDevices    = 64
)

// Device describes a host and its advertised TLS certificate fingerprint.
// The fingerprint from discovery still needs verification during pairing.
type Device struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Address     string `json:"address"`
	MAC         string `json:"mac,omitempty"`
	Fingerprint string `json:"-"`
}

type announcement struct {
	Protocol    string `json:"protocol"`
	Version     int    `json:"version"`
	Name        string `json:"name"`
	Fingerprint string `json:"fingerprint"`
	Port        uint16 `json:"port"`
	MAC         string `json:"mac,omitempty"`
}

type subnet struct {
	local     netip.Addr
	network   netip.Prefix
	broadcast netip.Addr
	mac       string
}

type seenDevice struct {
	device Device
	seen   time.Time
}

// Service receives and sends discovery announcements until closed.
type Service struct {
	conn        *net.UDPConn
	cancel      context.CancelFunc
	done        chan struct{}
	announceNow chan struct{}

	mu      sync.Mutex
	name    string
	devices map[string]seenDevice
	subnets []subnet
}

// Start discovers peers and advertises local on directly connected IPv4
// networks. Local's address must be the TLS listener address. A wildcard
// listener is advertised on every eligible network.
func Start(ctx context.Context, local Device) (*Service, error) {
	return start(ctx, local, Port)
}

// Listen receives nearby hosts' announcements without publishing a device or
// opening a remote-control listener on this computer.
func Listen(ctx context.Context) (*Service, error) {
	return listen(ctx, Port, netip.Addr{}, announcement{})
}

// Scan passively listens for LAN discovery announcements for duration without
// broadcasting its own presence. Used by CLI diagnostics when no desktop app
// is holding UDP port 48732.
func Scan(ctx context.Context, duration time.Duration) ([]Device, error) {
	if duration <= 0 {
		duration = 3 * time.Second
	}
	scanCtx, cancel := context.WithTimeout(ctx, duration)
	defer cancel()
	conn, err := (&net.ListenConfig{}).ListenPacket(scanCtx, "udp4", ":"+strconv.Itoa(Port))
	if err != nil {
		return nil, fmt.Errorf("listen for LAN discovery on UDP port %d: %w", Port, err)
	}
	udpConn := conn.(*net.UDPConn)
	defer udpConn.Close()
	stop := context.AfterFunc(scanCtx, func() { _ = udpConn.Close() })
	defer stop()

	subnets := localSubnets()
	found := make(map[string]Device)
	buf := make([]byte, 65536)
	for {
		n, sender, err := udpConn.ReadFromUDPAddrPort(buf)
		if err != nil {
			break
		}
		addr := sender.Addr().Unmap()
		if !onSubnet(addr, subnets) {
			continue
		}
		if peer, ok := decode(buf[:n], addr, ""); ok {
			found[peer.ID] = peer
		}
	}
	devices := make([]Device, 0, len(found))
	for _, d := range found {
		devices = append(devices, d)
	}
	sort.Slice(devices, func(i, j int) bool {
		if devices[i].Name == devices[j].Name {
			return devices[i].ID < devices[j].ID
		}
		return devices[i].Name < devices[j].Name
	})
	return devices, nil
}

func start(ctx context.Context, local Device, port int) (*Service, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	addr, err := netip.ParseAddrPort(local.Address)
	if err != nil || !addr.Addr().Is4() || addr.Port() == 0 {
		return nil, errors.New("discovery requires a local IPv4 listener address and port")
	}
	name, nameOK := deviceName(local.Name)
	fingerprint, fingerprintOK := deviceFingerprint(local.Fingerprint)
	if !nameOK || !fingerprintOK {
		return nil, errors.New("discovery requires a device name and a SHA-256 fingerprint")
	}
	msg := announcement{
		Protocol: protocol, Version: version, Name: name, Fingerprint: fingerprint, Port: addr.Port(),
	}
	return listen(ctx, port, addr.Addr(), msg)
}

func listen(ctx context.Context, port int, bind netip.Addr, msg announcement) (*Service, error) {
	listener := net.ListenConfig{Control: listenControl}
	conn, err := listener.ListenPacket(ctx, "udp4", ":"+strconv.Itoa(port))
	if err != nil {
		return nil, fmt.Errorf("listen for LAN discovery on UDP port %d: %w", port, err)
	}
	ctx, cancel := context.WithCancel(ctx)
	s := &Service{
		conn:        conn.(*net.UDPConn),
		cancel:      cancel,
		done:        make(chan struct{}),
		announceNow: make(chan struct{}, 1),
		name:        msg.Name,
		devices:     make(map[string]seenDevice),
		subnets:     localSubnets(),
	}
	go s.run(ctx, bind, msg)
	return s, nil
}

// SetName updates the advertised host name and immediately broadcasts a fresh
// LAN discovery packet so nearby devices reflect the new name within a second.
func (s *Service) SetName(raw string) bool {
	if s == nil {
		return false
	}
	name, ok := deviceName(raw)
	if !ok {
		return false
	}
	s.mu.Lock()
	s.name = name
	s.mu.Unlock()
	select {
	case s.announceNow <- struct{}{}:
	default:
	}
	return true
}

// Devices returns a snapshot of hosts heard from in the last seven seconds.
func (s *Service) Devices() []Device {
	s.mu.Lock()
	s.expire(time.Now())
	devices := make([]Device, 0, len(s.devices))
	for _, peer := range s.devices {
		devices = append(devices, peer.device)
	}
	s.mu.Unlock()

	sort.Slice(devices, func(i, j int) bool {
		if devices[i].Name == devices[j].Name {
			return devices[i].ID < devices[j].ID
		}
		return devices[i].Name < devices[j].Name
	})
	return devices
}

// Close stops discovery. It is safe to call more than once.
func (s *Service) Close() error {
	s.cancel()
	<-s.done
	return nil
}

func (s *Service) run(ctx context.Context, bind netip.Addr, msg announcement) {
	defer close(s.done)
	readerDone := make(chan struct{})
	go func(fingerprint string) {
		defer close(readerDone)
		defer s.cancel()
		s.receive(fingerprint)
	}(msg.Fingerprint)
	defer func() {
		_ = s.conn.Close()
		<-readerDone
		s.mu.Lock()
		clear(s.devices)
		s.mu.Unlock()
	}()

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	port := s.conn.LocalAddr().(*net.UDPAddr).AddrPort().Port()
	for {
		if ctx.Err() != nil {
			return
		}
		s.mu.Lock()
		networks := s.subnets
		msg.Name = s.name
		s.mu.Unlock()
		for _, network := range networks {
			if ctx.Err() != nil {
				return
			}
			if bind.IsValid() && (bind.IsUnspecified() || bind == network.local) {
				msg.MAC = network.mac
				packet, err := json.Marshal(msg)
				if err == nil && len(packet) <= maxPacketSize {
					_ = broadcast(network, port, packet)
				}
			}
		}

		select {
		case <-ctx.Done():
			return
		case <-s.announceNow:
			continue
		case <-ticker.C:
		}
		networks = localSubnets()
		s.mu.Lock()
		s.subnets = networks
		s.expire(time.Now())
		s.mu.Unlock()
	}
}

func (s *Service) receive(fingerprint string) {
	// A full UDP buffer also lets Windows discard oversized datagrams without
	// turning a truncated read into a socket error.
	buffer := make([]byte, 65536)
	for {
		n, sender, err := s.conn.ReadFromUDPAddrPort(buffer)
		if err != nil {
			return
		}
		address := sender.Addr().Unmap()
		peer, ok := decode(buffer[:n], address, fingerprint)
		if ok {
			s.record(peer, address, time.Now())
		}
	}
}

func (s *Service) record(peer Device, address netip.Addr, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !onSubnet(address, s.subnets) {
		return
	}
	if _, exists := s.devices[peer.ID]; !exists && len(s.devices) >= maxDevices {
		s.expire(now)
		if len(s.devices) >= maxDevices {
			return
		}
	}
	s.devices[peer.ID] = seenDevice{device: peer, seen: now}
}

func (s *Service) expire(now time.Time) {
	for id, peer := range s.devices {
		if now.Sub(peer.seen) >= expiry {
			delete(s.devices, id)
		}
	}
}

func decode(packet []byte, address netip.Addr, self string) (Device, bool) {
	if len(packet) == 0 || len(packet) > maxPacketSize || !utf8.Valid(packet) || !privateIPv4(address) {
		return Device{}, false
	}
	var msg announcement
	if err := json.Unmarshal(packet, &msg); err != nil || msg.Protocol != protocol || msg.Version != version || msg.Port == 0 {
		return Device{}, false
	}
	name, nameOK := deviceName(msg.Name)
	fingerprint, fingerprintOK := deviceFingerprint(msg.Fingerprint)
	if !nameOK || !fingerprintOK || fingerprint == self {
		return Device{}, false
	}
	mac, _ := parseWakeMAC(msg.MAC)
	return Device{
		ID:          fingerprint,
		Name:        name,
		Address:     netip.AddrPortFrom(address, msg.Port).String(),
		MAC:         mac.String(),
		Fingerprint: fingerprint,
	}, true
}

func deviceName(value string) (string, bool) {
	value = strings.TrimSpace(value)
	if value == "" || !utf8.ValidString(value) || utf8.RuneCountInString(value) > maxNameRunes {
		return "", false
	}
	for _, r := range value {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return "", false
		}
	}
	return value, true
}

func deviceFingerprint(value string) (string, bool) {
	if len(value) != 64 {
		return "", false
	}
	var digest [32]byte
	if _, err := hex.Decode(digest[:], []byte(value)); err != nil {
		return "", false
	}
	return strings.ToLower(value), true
}

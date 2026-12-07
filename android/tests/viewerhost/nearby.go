package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"lanremote/internal/discovery"
	"lanremote/internal/netinfo"
	"lanremote/internal/pairing"
	"lanremote/internal/signaling"
)

const fixtureName = "邻桌色条测试"

// This sender implements the production announcement wire format without binding 48732,
// which may already be owned by the desktop app. Only public discovery data goes on the LAN.
func announce(ctx context.Context, scope network, invite pairing.Invite) (func(), error) {
	var destination netip.AddrPort
	for _, iface := range netinfo.Interfaces() {
		p := iface.Prefix
		if iface.Addr != scope.local || !p.IsValid() || p.Bits() < 1 || p.Bits() > 30 || !p.Contains(scope.phone) {
			continue
		}
		bits := p.Masked().Addr().As4()
		base := binary.BigEndian.Uint32(bits[:])
		binary.BigEndian.PutUint32(bits[:], base|(1<<(32-p.Bits())-1))
		last := netip.AddrFrom4(bits)
		if scope.phone != last && scope.phone != p.Masked().Addr() && pairing.IsLocal(last) {
			destination = netip.AddrPortFrom(last, discovery.Port)
			break
		}
	}
	if !destination.IsValid() {
		return nil, errors.New("nearby test needs the specified phone on the selected local IPv4 subnet")
	}
	packet, err := json.Marshal(struct {
		Protocol    string `json:"protocol"`
		Version     int    `json:"version"`
		Name        string `json:"name"`
		Fingerprint string `json:"fingerprint"`
		Port        uint16 `json:"port"`
	}{"lanremote", 1, fixtureName, hex.EncodeToString(invite.Fingerprint[:]), invite.Address.Port()})
	if err != nil {
		return nil, err
	}
	socket, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.AddrPortFrom(scope.local, 0)))
	if err != nil {
		return nil, err
	}
	send := func() error {
		if err := socket.SetWriteDeadline(time.Now().Add(300 * time.Millisecond)); err != nil {
			return err
		}
		_, err := socket.WriteToUDPAddrPort(packet, destination)
		return err
	}
	if err := send(); err != nil {
		socket.Close()
		return nil, err
	}
	log.Printf("nearby announcement: %s -> %s (test name %q)", scope.local, destination, fixtureName)
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer socket.Close()
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := send(); err != nil {
					log.Printf("nearby announcement failed: %v", err)
				}
			}
		}
	}()
	return func() { cancel(); <-done }, nil
}

func (h *fixture) request(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Name string `json:"name"`
	}
	if err := signaling.ReadJSON(w, r, &request); err != nil || request.Name == "" || len(request.Name) > 128 ||
		strings.TrimSpace(request.Name) != request.Name || utf8.RuneCountInString(request.Name) > 64 ||
		strings.ContainsFunc(request.Name, func(c rune) bool { return unicode.IsControl(c) || unicode.Is(unicode.Cf, c) }) {
		signaling.Error(w, 400, "请求中的设备名称无效")
		return
	}
	h.mu.Lock()
	if h.peer != nil {
		h.mu.Unlock()
		signaling.Error(w, 409, "测试主机已有连接")
		return
	}
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		h.mu.Unlock()
		signaling.Error(w, 500, "无法生成本轮授权")
		return
	}
	invite := h.invite
	invite.Token = base64.RawURLEncoding.EncodeToString(secret[:])
	h.grant = invite.Token
	h.grantExpires = time.Now().Add(15 * time.Second)
	h.mu.Unlock()
	log.Print("nearby request: issued one-use 15s grant to test phone")
	signaling.JSON(w, 200, struct {
		Invite string `json:"invite"`
	}{invite.String()})
}

package host

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/webrtc/v4"

	"lanremote/internal/netinfo"
	"lanremote/internal/pairing"
	"lanremote/internal/signaling"
)

type networkBinding struct {
	tcp    *net.TCPListener
	mux    ice.UDPMux
	local  netip.AddrPort
	prefix atomic.Value // netip.Prefix; the attached subnet may change without the address changing.
	ready  atomic.Bool
	// Keep admission for UDP and HTTPS synchronized for this listener.
	allows func(netip.Addr) bool
}

// networkListeners owns matching TCP and UDP sockets per eligible address. It
// exposes their current addresses as one ICE mux to new sessions.
type networkListeners struct {
	mu       sync.RWMutex
	bindings map[netip.AddrPort]*networkBinding
	primary  *networkBinding
	options  Options
}

func listenNetworks(options Options) (*networkListeners, error) {
	if !pairing.IsLocal(options.Listen.Addr()) {
		return nil, errors.New("只能监听具体的私有网络地址")
	}
	switch options.NetworkScope {
	case "", pairing.ScopePrivate, pairing.ScopeLAN:
	case pairing.ScopeCustom:
		if len(options.AllowedCIDRs) == 0 || len(options.AllowedCIDRs) > pairing.MaxAllowedCIDRs {
			return nil, fmt.Errorf("自定义网络范围需要填写 1 到 %d 个允许连接的 CIDR 网段", pairing.MaxAllowedCIDRs)
		}
		for _, prefix := range options.AllowedCIDRs {
			if !pairing.IsLocalPrefix(prefix) {
				return nil, fmt.Errorf("自定义网段必须属于私有或组网地址范围，不支持：%s", prefix)
			}
		}
	default:
		return nil, errors.New("网络范围设置无效")
	}
	local := options.Listen.Addr()
	options.Listen = netip.AddrPortFrom(local.Unmap(), options.Listen.Port())
	options.AllowedCIDRs = slices.Clone(options.AllowedCIDRs)
	n := &networkListeners{bindings: make(map[netip.AddrPort]*networkBinding), options: options}
	local = options.Listen.Addr()
	interfaces := netinfo.Interfaces()
	nic := netinfo.Interface{Addr: local}
	for _, iface := range interfaces {
		if iface.Addr == local {
			nic = iface
			break
		}
	}
	if options.NetworkScope == pairing.ScopeLAN && !local.IsLoopback() && !nic.Physical() {
		return nil, errors.New("仅局域网模式需要监听物理网卡地址")
	}
	primary, err := n.add(options.Listen, nic.Prefix)
	if err != nil && options.MultiInterface && !local.IsLoopback() {
		for _, alternate := range netinfo.Ranked(interfaces) {
			if alternate.Addr == local || !n.admitsInterface(alternate) {
				continue
			}
			address := netip.AddrPortFrom(alternate.Addr, options.Listen.Port())
			if candidate, alternateErr := n.add(address, alternate.Prefix); alternateErr == nil {
				primary, err = candidate, nil
				break
			}
		}
	}
	if err != nil {
		return nil, err
	}
	n.primary = primary
	return n, nil
}

func (n *networkListeners) add(requested netip.AddrPort, prefix netip.Prefix) (*networkBinding, error) {
	tcp, udp, err := listenPair(requested)
	if err != nil {
		return nil, err
	}
	local := normalizedEndpoint(tcp.Addr().(*net.TCPAddr).AddrPort())
	binding := &networkBinding{tcp: tcp, local: local}
	binding.ready.Store(true)
	binding.prefix.Store(prefix)
	binding.allows = n.admission(local.Addr(), func() netip.Prefix { return binding.prefix.Load().(netip.Prefix) })
	binding.mux = webrtc.NewICEUDPMux(nil, &privatePacketConn{PacketConn: udp, udp: udp, allows: binding.allows})
	n.mu.Lock()
	n.bindings[local] = binding
	n.mu.Unlock()
	return binding, nil
}

func (n *networkListeners) admission(local netip.Addr, subnet func() netip.Prefix) func(netip.Addr) bool {
	return func(peer netip.Addr) bool {
		peer = peer.Unmap().WithZone("")
		if local.IsLoopback() || peer.IsLoopback() {
			return local.IsLoopback() && peer.IsLoopback()
		}
		switch n.options.NetworkScope {
		case pairing.ScopeLAN:
			prefix := subnet()
			return pairing.IsLocal(peer) && prefix.Bits() > 0 && prefix.Contains(peer)
		case pairing.ScopeCustom:
			return pairing.IsAllowedPeer(peer, n.options.AllowedCIDRs)
		default:
			return pairing.IsLocal(peer)
		}
	}
}

func (n *networkListeners) admitsInterface(nic netinfo.Interface) bool {
	return nic.Link != netinfo.Virtual && (n.options.NetworkScope != pairing.ScopeLAN || nic.Physical())
}

func (n *networkListeners) syncAdditional(server *http.Server, logger *log.Logger, failed map[netip.AddrPort]bool) {
	desired := make(map[netip.AddrPort]bool)
	for _, nic := range netinfo.Interfaces() {
		if !n.admitsInterface(nic) {
			continue
		}
		address := netip.AddrPortFrom(nic.Addr, n.primary.local.Port())
		desired[address] = true
		if binding := n.binding(address); binding != nil {
			binding.prefix.Store(nic.Prefix)
			continue
		}
		binding, err := n.add(address, nic.Prefix)
		if err != nil {
			if logger != nil && !failed[address] {
				logger.Printf("[host] 暂无法监听 %s，将后台重试: %v", address, err)
			}
			failed[address] = true
			continue
		}
		delete(failed, address)
		if logger != nil {
			logger.Printf("[host] 已新增监听 %s (%s/%s)", address, nic.Name, nic.Link)
		}
		go func() {
			if err := server.ServeTLS(binding.tcp, "", ""); err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) && logger != nil {
				logger.Printf("[host] 监听 %s 已停止: %v", address, err)
			}
		}()
	}
	var removed []*networkBinding
	n.mu.Lock()
	for address, binding := range n.bindings {
		if !desired[address] {
			binding.ready.Store(false)
			if binding == n.primary {
				binding.prefix.Store(netip.Prefix{})
			} else {
				delete(n.bindings, address)
				removed = append(removed, binding)
			}
		} else {
			binding.ready.Store(true)
		}
	}
	n.mu.Unlock()
	for _, binding := range removed {
		_ = binding.tcp.Close()
		_ = binding.mux.Close()
	}
	for address := range failed {
		if !desired[address] {
			delete(failed, address)
		}
	}
}

func (n *networkListeners) follow(ctx context.Context, server *http.Server, logger *log.Logger) <-chan struct{} {
	done := make(chan struct{})
	if !n.options.MultiInterface || n.primary.local.Addr().IsLoopback() {
		close(done)
		return done
	}
	failed := make(map[netip.AddrPort]bool)
	n.syncAdditional(server, logger, failed)
	go func() {
		defer close(done)
		ticker := time.NewTicker(3 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				n.syncAdditional(server, logger, failed)
			}
		}
	}()
	return done
}

func (n *networkListeners) binding(addr netip.AddrPort) *networkBinding {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return n.bindings[addr]
}

func (n *networkListeners) hasLocal(addr netip.Addr) bool {
	addr = addr.Unmap().WithZone("")
	n.mu.RLock()
	defer n.mu.RUnlock()
	for _, binding := range n.bindings {
		if binding.ready.Load() && binding.local.Addr().Unmap().WithZone("") == addr {
			return true
		}
	}
	return false
}

func (n *networkListeners) allowsPeer(ip net.IP) bool {
	peer, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	n.mu.RLock()
	defer n.mu.RUnlock()
	for _, binding := range n.bindings {
		if binding.ready.Load() && binding.allows(peer) {
			return true
		}
	}
	return false
}

func (n *networkListeners) GetListenAddresses() []net.Addr {
	n.mu.RLock()
	defer n.mu.RUnlock()
	addresses := make([]net.Addr, 0, len(n.bindings))
	if n.primary.ready.Load() {
		addresses = append(addresses, n.primary.mux.GetListenAddresses()...)
	}
	for _, binding := range n.bindings {
		if binding != n.primary && binding.ready.Load() {
			addresses = append(addresses, binding.mux.GetListenAddresses()...)
		}
	}
	return addresses
}

func (n *networkListeners) GetConn(ufrag string, addr net.Addr) (net.PacketConn, error) {
	if udp, ok := addr.(*net.UDPAddr); ok {
		if binding := n.binding(normalizedEndpoint(udp.AddrPort())); binding != nil {
			return binding.mux.GetConn(ufrag, addr)
		}
	}
	return nil, fmt.Errorf("监听地址 %s 已不可用", addr)
}

func (n *networkListeners) RemoveConnByUfrag(ufrag string) {
	n.mu.RLock()
	defer n.mu.RUnlock()
	for _, binding := range n.bindings {
		binding.mux.RemoveConnByUfrag(ufrag)
	}
}

func (n *networkListeners) Close() error {
	n.mu.Lock()
	bindings := n.bindings
	n.bindings = make(map[netip.AddrPort]*networkBinding)
	n.mu.Unlock()
	for _, binding := range bindings {
		_ = binding.tcp.Close()
		_ = binding.mux.Close()
	}
	return nil
}

type privatePacketConn struct {
	net.PacketConn
	udp    *net.UDPConn
	allows func(netip.Addr) bool
}

func (c *privatePacketConn) ReadFrom(b []byte) (int, net.Addr, error) {
	n, addr, err := c.ReadFromAddrPort(b)
	return n, net.UDPAddrFromAddrPort(addr), err
}

func (c *privatePacketConn) ReadFromAddrPort(b []byte) (int, netip.AddrPort, error) {
	for {
		n, addr, err := c.udp.ReadFromUDPAddrPort(b)
		if err != nil || c.allows(addr.Addr()) {
			return n, addr, err
		}
	}
}

func (c *privatePacketConn) WriteTo(b []byte, addr net.Addr) (int, error) {
	udp, ok := addr.(*net.UDPAddr)
	if !ok {
		return 0, errors.New("无效的 ICE UDP 地址")
	}
	return c.WriteToAddrPort(b, udp.AddrPort())
}

func (c *privatePacketConn) WriteToAddrPort(b []byte, addr netip.AddrPort) (int, error) {
	if !c.allows(addr.Addr()) {
		return 0, errors.New("ICE 地址不在允许范围内")
	}
	return c.udp.WriteToUDPAddrPort(b, addr)
}

func normalizedEndpoint(ap netip.AddrPort) netip.AddrPort {
	return netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())
}

func requestLocalAddress(r *http.Request) netip.AddrPort {
	addr, ok := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
	if !ok {
		return netip.AddrPort{}
	}
	return normalizedEndpoint(addr.AddrPort())
}

type admittedPeerKey struct{}

func (n *networkListeners) requirePeer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		remote, err := netip.ParseAddrPort(r.RemoteAddr)
		binding := n.binding(requestLocalAddress(r))
		if err != nil || binding == nil || !binding.ready.Load() || !binding.allows(remote.Addr()) {
			signaling.Error(w, http.StatusForbidden, "来源地址不在被控端允许的网络范围内")
			return
		}
		ctx := context.WithValue(r.Context(), admittedPeerKey{}, remote.Addr().Unmap())
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (h *host) pairingInvites() []pairing.Invite {
	if h.listeners == nil {
		return []pairing.Invite{h.invite}
	}
	var invites []pairing.Invite
	for _, nic := range h.listeners.GetListenAddresses() {
		udp, ok := nic.(*net.UDPAddr)
		if !ok {
			continue
		}
		invite := h.invite
		invite.Address = normalizedEndpoint(udp.AddrPort())
		invites = append(invites, invite)
	}
	start := 0
	if len(invites) > 0 && invites[0].Address == h.invite.Address {
		start = 1
	}
	slices.SortFunc(invites[start:], func(a, b pairing.Invite) int { return a.Address.Compare(b.Address) })
	return invites
}

func pairingAddresses(invites []pairing.Invite) []string {
	addresses := make([]string, 0, len(invites))
	for _, invite := range invites {
		addresses = append(addresses, invite.Authority())
	}
	return addresses
}

package pairing

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type NetworkScope string

const (
	ScopePrivate NetworkScope = "private"
	ScopeLAN     NetworkScope = "lan"
	ScopeCustom  NetworkScope = "custom"

	// MaxAllowedCIDRs caps custom allowlists consistently across CLI, desktop UI,
	// and validation helpers.
	MaxAllowedCIDRs = 32
)

var (
	sharedAddressRange = netip.MustParsePrefix("100.64.0.0/10")

	localPrefixes = []netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("172.16.0.0/12"),
		netip.MustParsePrefix("192.168.0.0/16"),
		sharedAddressRange,
		netip.MustParsePrefix("169.254.0.0/16"),
		netip.MustParsePrefix("127.0.0.0/8"),
		netip.MustParsePrefix("fc00::/7"),
		netip.MustParsePrefix("fe80::/10"),
		netip.MustParsePrefix("::1/128"),
	}
)

func IsOverlayAddress(ip netip.Addr) bool {
	return sharedAddressRange.Contains(ip.Unmap())
}

// IsLocal reports whether an address belongs to the default private/overlay scope.
func IsLocal(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || IsOverlayAddress(ip)
}

// IsLocalPrefix reports whether every address in prefix is within a private,
// overlay (100.64.0.0/10), link-local, or loopback range.
func IsLocalPrefix(prefix netip.Prefix) bool {
	if !prefix.IsValid() || prefix.Bits() == 0 || prefix.Addr().Is4In6() {
		return false
	}
	prefix = prefix.Masked()
	for _, base := range localPrefixes {
		if base.Contains(prefix.Addr()) && prefix.Bits() >= base.Bits() {
			return true
		}
	}
	return false
}

// IsAllowedPeer applies the custom source allowlist when one is configured.
// Both default and custom scopes stay within private/overlay/local boundaries so
// host admission matches client-side endpoint validation.
func IsAllowedPeer(ip netip.Addr, customCIDRs []netip.Prefix) bool {
	ip = ip.Unmap().WithZone("")
	if !ip.IsValid() || !IsLocal(ip) {
		return false
	}
	if len(customCIDRs) == 0 {
		return true
	}
	for _, prefix := range customCIDRs {
		if prefix.Contains(ip) {
			return true
		}
	}
	return false
}

// ParseCIDRs accepts comma- or whitespace-delimited private/overlay network prefixes.
func ParseCIDRs(raw string) ([]netip.Prefix, error) {
	var prefixes []netip.Prefix
	seen := make(map[netip.Prefix]bool)
	for _, value := range strings.Fields(strings.ReplaceAll(raw, ",", " ")) {
		prefix, err := netip.ParsePrefix(value)
		if err != nil || prefix.Bits() == 0 {
			return nil, errors.New("请输入有效的 CIDR 网段，例如 10.8.0.0/24、100.64.0.0/10 或 fd00::/8")
		}
		if prefix.Addr().Is4In6() {
			bits := prefix.Bits() - 96
			if bits <= 0 {
				return nil, errors.New("IPv4 映射网段需要指定 IPv4 子网")
			}
			prefix = netip.PrefixFrom(prefix.Addr().Unmap(), bits)
		}
		prefix = prefix.Masked()
		if !IsLocalPrefix(prefix) {
			return nil, fmt.Errorf("自定义网段必须属于私有或组网地址范围（RFC1918 / 100.64.0.0/10 / fc00::/7），不支持公网网段：%s", prefix)
		}
		if !seen[prefix] {
			seen[prefix] = true
			prefixes = append(prefixes, prefix)
		}
		if len(prefixes) > MaxAllowedCIDRs {
			return nil, fmt.Errorf("最多可填写 %d 个 CIDR 网段", MaxAllowedCIDRs)
		}
	}
	return prefixes, nil
}

var errEndpoint = errors.New("请填写私有 IPv4、IPv6 或主机名及端口，例如 100.64.1.20:48731 或 [fd00::20]:48731")

// WithEndpoint updates the connection address while retaining the existing pin
// and authorization token.
func (i Invite) WithEndpoint(raw string) (Invite, error) {
	raw = strings.TrimSpace(raw)
	if address, err := netip.ParseAddrPort(raw); err == nil {
		ip := address.Addr().Unmap()
		if address.Port() == 0 || !IsLocal(ip) || (ip.Is6() && ip.IsLinkLocalUnicast() && ip.Zone() == "") {
			return Invite{}, errEndpoint
		}
		i.Address = netip.AddrPortFrom(ip, address.Port())
		i.hostname, i.port = "", 0
		return i, nil
	}
	host, portText, err := net.SplitHostPort(raw)
	port, portErr := strconv.ParseUint(portText, 10, 16)
	if err != nil || portErr != nil || port == 0 || !dnsName(host) {
		return Invite{}, errEndpoint
	}
	i.Address = netip.AddrPort{}
	i.hostname, i.port = strings.ToLower(host), uint16(port)
	return i, nil
}

func dnsName(host string) bool {
	host = strings.TrimSuffix(host, ".")
	if len(host) == 0 || len(host) > 253 {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

func (i Invite) endpoint() string {
	if i.hostname != "" {
		return net.JoinHostPort(i.hostname, strconv.Itoa(int(i.port)))
	}
	return i.Address.String()
}

// Authority is escaped for use as the host component of a URL.
func (i Invite) Authority() string {
	return strings.TrimPrefix((&url.URL{Host: i.endpoint()}).String(), "//")
}

func (i Invite) Resolve(ctx context.Context) ([]netip.AddrPort, error) {
	if i.hostname == "" {
		if i.Address.Port() != 0 && IsLocal(i.Address.Addr()) {
			return []netip.AddrPort{i.Address}, nil
		}
		return nil, errEndpoint
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", i.hostname)
	if err != nil {
		return nil, err
	}
	var addresses []netip.AddrPort
	seen := map[netip.Addr]bool{}
	for _, ip := range ips {
		ip = ip.Unmap()
		if !IsLocal(ip) || ip.IsLoopback() || (ip.Is6() && ip.IsLinkLocalUnicast()) || seen[ip] {
			continue
		}
		seen[ip] = true
		addresses = append(addresses, netip.AddrPortFrom(ip, i.port))
		if len(addresses) == 8 {
			break
		}
	}
	if len(addresses) == 0 {
		return nil, errors.New("主机名未解析到可用的私有网络地址")
	}
	return addresses, nil
}

// DialContext resolves and checks the address once, then dials the checked
// numeric addresses. The TLS connection still has to match the invite pin.
func (i Invite) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	if !strings.EqualFold(address, i.endpoint()) {
		return nil, errEndpoint
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	addresses, err := i.Resolve(ctx)
	if err != nil {
		return nil, err
	}
	timeout := 4 * time.Second
	if len(addresses) > 1 {
		timeout = time.Second
	}
	dialer := net.Dialer{Timeout: timeout}
	for _, endpoint := range addresses {
		var conn net.Conn
		conn, err = dialer.DialContext(ctx, network, endpoint.String())
		if err == nil {
			return conn, nil
		}
		if ctx.Err() != nil {
			break
		}
	}
	return nil, err
}

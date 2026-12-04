package discovery

import (
	"encoding/binary"
	"net"
	"net/netip"
	"time"
)

func privateIPv4(address netip.Addr) bool {
	return address.Is4() && (address.IsPrivate() || address.IsLinkLocalUnicast())
}

func onSubnet(address netip.Addr, subnets []subnet) bool {
	for _, subnet := range subnets {
		if addressOnSubnet(address, subnet) {
			return true
		}
	}
	return false
}

func addressOnSubnet(address netip.Addr, subnet subnet) bool {
	return subnet.network.Contains(address) && address != subnet.network.Addr() && address != subnet.broadcast
}

func localSubnets() []subnet {
	interfaces, _ := net.Interfaces()
	var subnets []subnet
	for _, iface := range interfaces {
		if iface.Flags&(net.FlagUp|net.FlagBroadcast) != net.FlagUp|net.FlagBroadcast || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		mac := ""
		if validWakeMAC(iface.HardwareAddr) {
			mac = iface.HardwareAddr.String()
		}
		addresses, _ := iface.Addrs()
		for _, address := range addresses {
			prefix, err := netip.ParsePrefix(address.String())
			if err != nil || !privateIPv4(prefix.Addr()) || prefix.Bits() <= 0 || prefix.Bits() >= 31 {
				continue
			}
			destination := broadcastAddress(prefix)
			if !privateIPv4(destination) {
				continue
			}
			subnets = append(subnets, subnet{
				local: prefix.Addr(), network: prefix.Masked(), broadcast: destination, mac: mac,
			})
		}
	}
	return subnets
}

func broadcastAddress(prefix netip.Prefix) netip.Addr {
	address := prefix.Masked().Addr().As4()
	hostBits := uint32(1)<<(32-prefix.Bits()) - 1
	binary.BigEndian.PutUint32(address[:], binary.BigEndian.Uint32(address[:])|hostBits)
	return netip.AddrFrom4(address)
}

func broadcast(network subnet, port uint16, packet []byte) error {
	// Bind the source address explicitly in case two interfaces have overlapping
	// routes. The peer uses the UDP source address to reach the TLS listener.
	sender, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IP(network.local.AsSlice())})
	if err != nil {
		return err
	}
	defer sender.Close()
	if err := sender.SetWriteDeadline(time.Now().Add(200 * time.Millisecond)); err != nil {
		return err
	}
	_, err = sender.WriteToUDPAddrPort(packet, netip.AddrPortFrom(network.broadcast, port))
	return err
}

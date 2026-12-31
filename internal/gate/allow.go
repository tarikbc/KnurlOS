package gate

import (
	"net"
	"net/netip"
	"slices"
)

// home has the networks that are never a part of the internet.
var home = []netip.Prefix{
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("::1/128"),
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("fe80::/10"),
	netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("100.64.0.0/10"), // Tailscale and Meshnet
}

// Allowed says if an address may come in: the home network, a private network
// between devices, or one of our own networks. Never the internet.
func Allowed(a netip.Addr, own []netip.Prefix) bool {
	a = a.Unmap().WithZone("")
	in := func(p netip.Prefix) bool { return p.Contains(a) }
	return slices.ContainsFunc(home, in) || slices.ContainsFunc(own, in)
}

// ownNetworks gives the public networks of this server. At home, IPv6 gives a
// public address to each device. A public IPv4 network is not a home: there the
// neighbors are strangers.
func ownNetworks() []netip.Prefix {
	addrs, _ := net.InterfaceAddrs()
	var own []netip.Prefix
	for _, a := range addrs {
		n, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		ip, _ := netip.AddrFromSlice(n.IP)
		bits, _ := n.Mask.Size()
		if ip = ip.Unmap(); ip.Is6() && bits >= 64 {
			own = append(own, netip.PrefixFrom(ip, bits))
		}
	}
	return own
}

func allowedNow(a netip.Addr) bool {
	return Allowed(a, nil) || Allowed(a, ownNetworks())
}

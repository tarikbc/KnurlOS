package gate

import (
	"net/netip"
	"testing"
)

func TestAllowed(t *testing.T) {
	own := []netip.Prefix{netip.MustParsePrefix("2001:db8:1::/64")}
	for _, a := range []string{
		"127.0.0.1", "::1", "10.0.0.5", "172.16.0.1", "192.168.0.9", "169.254.1.1", "fe80::1", "fe80::1%eth0", "fd00::1",
		"100.64.0.1", "100.91.254.10", "::ffff:192.168.0.9", "2001:db8:1::9",
	} {
		if !Allowed(netip.MustParseAddr(a), own) {
			t.Errorf("%s must come in", a)
		}
	}
	for _, a := range []string{
		"8.8.8.8", "100.63.255.255", "100.128.0.1", "172.32.0.1", "2001:db8:2::9", "::ffff:8.8.8.8", "0.0.0.0", "::", "64:ff9b::a00:1",
	} {
		if Allowed(netip.MustParseAddr(a), own) {
			t.Errorf("%s must stay out", a)
		}
	}
	if Allowed(netip.Addr{}, own) {
		t.Error("an unknown address must stay out")
	}
}

// A rented server has a public IPv4 network with strangers in it.
func TestOwnNetworksAreIPv6(t *testing.T) {
	for _, p := range ownNetworks() {
		if !p.Addr().Is6() || p.Bits() < 64 {
			t.Errorf("%s", p)
		}
	}
}

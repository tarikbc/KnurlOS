package home

import (
	"net"
	"net/netip"
	"testing"
)

func addrs(all ...string) (list []netip.Addr) {
	for _, a := range all {
		list = append(list, netip.MustParseAddr(a))
	}
	return list
}

func TestAddresses(t *testing.T) {
	up := net.FlagUp | net.FlagRunning
	got := atHome([]card{
		{"lo", up | net.FlagLoopback, addrs("127.0.0.1", "::1")},
		{"docker0", up, addrs("172.17.0.1")},
		{"br-0a1b2c", up, addrs("172.18.0.1")},
		{"virbr0", up, addrs("192.168.122.1")},
		{"enp2s0", net.FlagUp, addrs("192.168.0.99")}, // no cable
		{"tailscale0", up | net.FlagPointToPoint, addrs("100.90.1.2")},
		{"enp1s0", up, addrs("fe80::1", "2001:db8::1", "192.168.0.23")},
		{"br0", up, addrs("10.0.0.2")},
	})
	want := addrs("192.168.0.23", "10.0.0.2")
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("%v", got)
	}
	got = atHome([]card{{"enp1s0", up, addrs("fe80::1", "2001:db8::1", "fd00::5")}})
	if len(got) != 1 || got[0] != addrs("fd00::5")[0] {
		t.Errorf("IPv6 only: %v", got)
	}
	if got = atHome([]card{{"lo", up | net.FlagLoopback, addrs("127.0.0.1")}}); len(got) != 0 {
		t.Errorf("no network: %v", got)
	}
}

func TestPrivate(t *testing.T) {
	up := net.FlagUp | net.FlagRunning
	lan := card{"enp2s0", up, addrs("192.168.1.20", "fd00::1")}
	for _, c := range []struct {
		cards      []card
		want, name string
	}{
		{[]card{lan}, "", ""},
		{[]card{lan, {"tailscale0", up | net.FlagPointToPoint, addrs("fd7a::1", "100.101.102.103")}}, "100.101.102.103", "Tailscale"},
		{[]card{{"nordlynx", up | net.FlagPointToPoint, addrs("100.64.0.9")}, lan}, "100.64.0.9", "Meshnet"},
		{[]card{{"wg0", up, addrs("100.127.255.254")}}, "100.127.255.254", ""},
		{[]card{{"wg0", up, addrs("100.128.0.1")}}, "", ""},
		{[]card{{"tailscale0", net.FlagPointToPoint, addrs("100.101.102.103")}}, "", ""}, // it is off
	} {
		got, name := private(c.cards)
		if want, _ := netip.ParseAddr(c.want); got != want || name != c.name {
			t.Errorf("%v: %v %q", c.cards, got, name)
		}
	}
}

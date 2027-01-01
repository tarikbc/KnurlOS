// Package home finds the addresses of this server.
package home

import (
	"net"
	"net/netip"
	"slices"
	"strings"
)

const addrsMax = 3

type card struct {
	name  string
	flags net.Flags
	addrs []netip.Addr
}

// cardsNow gives the network cards with their addresses.
func cardsNow() (cards []card, err error) {
	all, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	for _, i := range all {
		c := card{name: i.Name, flags: i.Flags}
		list, err := i.Addrs()
		if err != nil {
			continue // the card went away
		}
		for _, a := range list {
			if p, err := netip.ParsePrefix(a.String()); err == nil {
				c.addrs = append(c.addrs, p.Addr().Unmap())
			}
		}
		cards = append(cards, c)
	}
	return cards, nil
}

// Addresses are the addresses that a phone at home can open.
func Addresses() ([]netip.Addr, error) {
	cards, err := cardsNow()
	return atHome(cards), err
}

// Private gives the address in a private network between devices, and the name of
// that network if we know it. The address is not valid if there is none.
func Private() (netip.Addr, string) {
	cards, _ := cardsNow()
	return private(cards)
}

// between has the addresses that Tailscale and Meshnet give to their devices.
var between = netip.MustParsePrefix("100.64.0.0/10")

func private(cards []card) (netip.Addr, string) {
	for _, c := range cards {
		i := slices.IndexFunc(c.addrs, between.Contains)
		if i < 0 || c.flags&net.FlagUp == 0 {
			continue
		}
		switch {
		case strings.HasPrefix(c.name, "tailscale"):
			return c.addrs[i], "Tailscale"
		case strings.HasPrefix(c.name, "nord"):
			return c.addrs[i], "Meshnet"
		}
		return c.addrs[i], ""
	}
	return netip.Addr{}, ""
}

// inside are network cards that exist only in the server, for containers and
// virtual machines.
var inside = []string{"docker", "br-", "veth", "virbr", "podman", "cni", "lxc"}

func atHome(cards []card) []netip.Addr {
	var v4, local, others []netip.Addr
	for _, c := range cards {
		// A private network such as Tailscale is point to point. The first visit
		// comes from home.
		if c.flags&net.FlagRunning == 0 || c.flags&(net.FlagLoopback|net.FlagPointToPoint) != 0 ||
			slices.ContainsFunc(inside, func(p string) bool { return strings.HasPrefix(c.name, p) }) {
			continue
		}
		for _, a := range c.addrs {
			switch {
			case a.IsLinkLocalUnicast(): // a browser cannot open it
			case a.Is4():
				v4 = append(v4, a)
			case a.IsPrivate():
				local = append(local, a)
			default:
				others = append(others, a)
			}
		}
	}
	switch {
	case len(v4) > 0:
		return v4[:min(len(v4), addrsMax)]
	case len(local) > 0:
		return local[:1]
	}
	return others[:min(len(others), 1)]
}

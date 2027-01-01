package gate

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"
)

// outbound resolves at connection time, rejects mixed answers, and dials an
// approved IP directly. TLS still verifies the original hostname. In particular,
// no second lookup, proxy, redirect or reused connection can change the route.
type outbound struct {
	lookup func(context.Context, string) ([]netip.Addr, error)
	dial   func(context.Context, string, string) (net.Conn, error)
	roots  *x509.CertPool
}

func internet() outbound {
	return outbound{
		lookup: func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host+".")
		},
		dial: (&net.Dialer{Timeout: 4 * time.Second}).DialContext,
	}
}

var blocked = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

var ipv6Global = netip.MustParsePrefix("2000::/3")

func publicIP(addr netip.Addr) bool {
	ip := addr.Unmap()
	return ip.IsGlobalUnicast() && ip.Zone() == "" && (ip.Is4() || ipv6Global.Contains(ip)) && !Allowed(ip, nil) && !slices.ContainsFunc(blocked, func(p netip.Prefix) bool { return p.Contains(ip) })
}
func validHost(host string) bool {
	if len(host) > 253 || !strings.Contains(host, ".") {
		return false
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return false
	}
	host = strings.ToLower(host)
	for _, suffix := range []string{".local", ".localhost", ".internal", ".home.arpa", ".localdomain", ".lan"} {
		if strings.HasSuffix(host, suffix) {
			return false
		}
	}
	for _, part := range strings.Split(host, ".") {
		if len(part) == 0 || len(part) > 63 || part[0] == '-' || part[len(part)-1] == '-' {
			return false
		}
		for _, r := range part {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
		}
	}
	return true
}

func validURL(raw string) bool {
	u, err := url.Parse(raw)
	return len(raw) <= 4096 && err == nil && u.Scheme == "https" && u.User == nil && u.Opaque == "" && !strings.ContainsAny(raw, "#\\ \t\r\n") &&
		validHost(u.Hostname()) && (u.Host == u.Hostname() || u.Host == u.Hostname()+":443")
}

var errDestination = errors.New("not a public destination")

func (out outbound) connect(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || !validHost(host) || (port != "443" && port != "465") {
		return nil, errDestination
	}
	ips, err := out.lookup(ctx, host)
	if err != nil || len(ips) == 0 {
		return nil, errDestination
	}
	// Public addresses on this machine and its own subnets also stay private.
	interfaces, err := net.InterfaceAddrs()
	if err != nil {
		return nil, errDestination
	}
	for _, ip := range ips {
		if !publicIP(ip) {
			return nil, errDestination
		}
		for _, a := range interfaces {
			if n, ok := a.(*net.IPNet); ok && n.Contains(ip.AsSlice()) {
				return nil, errDestination
			}
		}
	}
	for _, ip := range ips {
		conn, err := out.dial(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return nil, errDestination
}

func (out outbound) client() *http.Client {
	return &http.Client{Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{DialContext: out.connect, DisableKeepAlives: true, DisableCompression: true,
			TLSClientConfig:        &tls.Config{RootCAs: out.roots, MinVersion: tls.VersionTLS12},
			MaxResponseHeaderBytes: 16 << 10,
		},
	}
}

package main

import (
	"net"
	"net/netip"
	"strconv"
	"strings"
	"testing"
)

func TestGatePort(t *testing.T) {
	for value, want := range map[string]int{"": 443, "8443": 8443, " 8443 ": 8443} {
		if got, err := gatePort(value); err != nil || got != want {
			t.Errorf("%q: %d, %v", value, got, err)
		}
	}
	for _, value := range []string{"x", "0", "-1", "65536", "80"} {
		if _, err := gatePort(value); err == nil || !strings.Contains(err.Error(), "KNURLOS_PORT") {
			t.Errorf("%q: %v", value, err)
		}
	}
}

func TestGateSaysWhyItEnds(t *testing.T) {
	l, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	port := strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
	t.Setenv("STATE_DIRECTORY", t.TempDir())
	t.Setenv("KNURLOS_PORT", port)
	if code, _, errs := run(t, "gate"); code != 1 || !strings.Contains(errs, "port "+port+" ") {
		t.Fatalf("code %d, errs %q", code, errs)
	}
	t.Setenv("KNURLOS_PORT", "nonsense")
	if code, _, errs := run(t, "gate"); code != 1 || !strings.Contains(errs, "KNURLOS_PORT") {
		t.Fatalf("code %d, errs %q", code, errs)
	}
}

// A typing mistake in gate.env must not close the only way in.
func TestAddressConfig(t *testing.T) {
	for _, c := range []struct{ address, acme, home, directory string }{
		{"", "", "", ""},
		{" 192.168.7.2 ", "https://ca.example/dir", "192.168.7.2", "https://ca.example/dir"},
		{"192.168.7", "http://ca.example/dir", "", ""},
		{"fe80::1", "x", "", ""},
	} {
		got := addressConfig(func(name string) string {
			return map[string]string{"KNURLOS_ADDRESS": c.address, "KNURLOS_ACME": c.acme}[name]
		})
		if want, _ := netip.ParseAddr(c.home); got.Home != want || got.Directory != c.directory {
			t.Errorf("%+v: %v %q", c, got.Home, got.Directory)
		}
	}
}

package main

import (
	"net"
	"strconv"
	"strings"
	"testing"
)

func TestGatePort(t *testing.T) {
	for value, want := range map[string]int{"": 443, "8443": 8443, " 8443 ": 8443} {
		t.Setenv("KNURLOS_PORT", value)
		if got, err := gatePort(); err != nil || got != want {
			t.Errorf("%q: %d, %v", value, got, err)
		}
	}
	for _, value := range []string{"x", "0", "-1", "65536", "80"} {
		t.Setenv("KNURLOS_PORT", value)
		if _, err := gatePort(); err == nil || !strings.Contains(err.Error(), "KNURLOS_PORT") {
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

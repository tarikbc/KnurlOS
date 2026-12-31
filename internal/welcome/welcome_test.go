package welcome

import (
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func addrs(all ...string) (list []netip.Addr) {
	for _, a := range all {
		list = append(list, netip.MustParseAddr(a))
	}
	return list
}

func TestText(t *testing.T) {
	want := `KnurlOS is ready.

  Open this address on your phone or computer:   https://192.168.0.23
  Setup code:                                    K7M-Q2X

  The browser shows a warning the first time. The connection is encrypted, but
  the browser does not know this server yet. Choose "Advanced", then go on.
  Do this only in your home network.
`
	if got := Text(addrs("192.168.0.23"), 443, "K7M-Q2X", ""); got != want {
		t.Errorf("got:\n%s", got)
	}
}

func TestTextOfAddresses(t *testing.T) {
	for name, c := range map[string]struct {
		addrs []netip.Addr
		port  int
		want  []string
	}{
		"another port":    {addrs("192.168.0.23"), 8443, []string{"computer:   https://192.168.0.23:8443\n"}},
		"IPv6":            {addrs("fd00::5"), 443, []string{"https://[fd00::5]\n"}},
		"IPv6 and a port": {addrs("fd00::5"), 8443, []string{"https://[fd00::5]:8443\n"}},
		"two network cards": {addrs("192.168.0.23", "10.0.0.2"), 443, []string{
			"  Open this address on your phone or computer:   https://192.168.0.23\n",
			"  Or this one:                                   https://10.0.0.2\n",
		}},
	} {
		got := Text(c.addrs, c.port, "K7M-Q2X", "")
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: %q is not in:\n%s", name, w, got)
			}
		}
	}
}

func TestTextWithAnOwner(t *testing.T) {
	got := Text(addrs("192.168.0.23"), 443, "", "")
	if !strings.Contains(got, "https://192.168.0.23\n") || strings.Contains(got, "code") {
		t.Fatalf("got:\n%s", got)
	}
}

func TestTextWithoutANetwork(t *testing.T) {
	got := Text(nil, 443, "K7M-Q2X", "")
	if !strings.Contains(got, "Connect the network cable, then type sudo knurlos welcome.\n") || strings.Contains(got, "https") || strings.Contains(got, "K7M") {
		t.Fatalf("got:\n%s", got)
	}
}

func TestTextWithAPortInUse(t *testing.T) {
	want := `KnurlOS is installed. One step is left.

  Another program uses port 443. Set another port, for example 8443, with
  these commands:

    sudo mkdir -p /etc/knurlos
    echo KNURLOS_PORT=8443 | sudo tee /etc/knurlos/gate.env
    sudo systemctl restart knurlos-gate
    sudo knurlos welcome
`
	if got := Text(addrs("192.168.0.23"), 443, "K7M-Q2X", PortInUse(443)); got != want {
		t.Errorf("got:\n%s", got)
	}
	if got := PortInUse(8443); !strings.Contains(got, "for example 8444") || !strings.Contains(got, "KNURLOS_PORT=8444") {
		t.Errorf("8443 is in use too:\n%s", got)
	}
}

func TestNoLineIsLong(t *testing.T) {
	for _, text := range []string{Text(addrs("192.168.100.230"), 8443, "K7M-Q2X", ""), Text(nil, 443, "", ""), Text(nil, 443, "", PortInUse(443))} {
		for line := range strings.Lines(text) {
			if len(line) > 80 {
				t.Errorf("%d characters: %s", len(line), line)
			}
		}
	}
}

func portOf(t *testing.T, l net.Listener) int {
	t.Helper()
	t.Cleanup(func() { l.Close() })
	return l.Addr().(*net.TCPAddr).Port
}

func TestGateAnswers(t *testing.T) {
	server := func(status int, body string) int {
		s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/state" {
				t.Errorf("asked for %s", r.URL)
			}
			w.WriteHeader(status)
			io.WriteString(w, body)
		}))
		s.Config.ErrorLog = nil
		t.Cleanup(s.Close)
		return portOf(t, s.Listener)
	}
	closed, _ := net.Listen("tcp", "127.0.0.1:0")
	free := portOf(t, closed)
	closed.Close()
	other, _ := net.Listen("tcp", "127.0.0.1:0")
	go func() {
		for {
			c, err := other.Accept()
			if err != nil {
				return
			}
			io.WriteString(c, "SSH-2.0-OpenSSH\r\n")
			c.Close()
		}
	}()
	for name, c := range map[string]struct {
		port int
		want error
	}{
		"setup":                   {server(200, `{"setup":true}`), nil},
		"an owner":                {server(200, `{"setup":false,"person":null}`), nil},
		"the panel restarts":      {server(502, `{"error":"panel_down"}`), nil},
		"another web server":      {server(404, `not found`), ErrPortInUse},
		"another API":             {server(200, `{"name":"x"}`), ErrPortInUse},
		"another kind of service": {portOf(t, other), ErrPortInUse},
		"nobody":                  {free, ErrNoGate},
	} {
		if err := check(t.Context(), c.port, 1); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
}

func TestPortSetting(t *testing.T) {
	file := filepath.Join(t.TempDir(), "gate.env")
	if got, err := PortSetting(file); got != "" || err != nil {
		t.Errorf("no file: %q, %v", got, err)
	}
	for text, want := range map[string]string{
		"KNURLOS_PORT=8443":                         "8443",
		"# my port\n\n KNURLOS_PORT = \"8443\" \n":  "8443",
		"KNURLOS_PORT='8443'\nOTHER=1":              "8443",
		"KNURLOS_PORT=1\nKNURLOS_PORT=2\n":          "2",
		"#KNURLOS_PORT=8443\n;KNURLOS_PORT=8444\nX": "",
	} {
		os.WriteFile(file, []byte(text), 0o644)
		if got, err := PortSetting(file); got != want || err != nil {
			t.Errorf("%q: %q, %v", text, got, err)
		}
	}
}

func TestHomeAddresses(t *testing.T) {
	up := net.FlagUp | net.FlagRunning
	got := homeAddresses([]card{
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
	got = homeAddresses([]card{{"enp1s0", up, addrs("fe80::1", "2001:db8::1", "fd00::5")}})
	if len(got) != 1 || got[0] != addrs("fd00::5")[0] {
		t.Errorf("IPv6 only: %v", got)
	}
	if got = homeAddresses([]card{{"lo", up | net.FlagLoopback, addrs("127.0.0.1")}}); len(got) != 0 {
		t.Errorf("no network: %v", got)
	}
}

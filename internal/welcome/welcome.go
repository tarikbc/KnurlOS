// Package welcome makes the text that the installer shows at the end: the
// address of the panel and the setup code, or what is missing.
package welcome

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/tarikbc/KnurlOS/words"
)

const (
	securePort = 443
	otherPort  = 8443
	width      = 78
	addrsMax   = 3
)

var (
	ErrPortInUse = errors.New("another program has the port")
	ErrNoGate    = errors.New("the gate does not run")
)

// Text gives the whole text. Without a code an owner exists already. problem
// takes the place of the address: see PortInUse.
func Text(addrs []netip.Addr, port int, code, problem string) string {
	if len(addrs) == 0 && problem == "" {
		problem = wrap(words.T("welcome.cable"))
	}
	if problem != "" {
		return words.T("welcome.missing") + "\n\n" + problem
	}

	type line struct{ label, value string }
	var lines []line
	for i, a := range addrs {
		label := words.T("welcome.open")
		if i > 0 {
			label = words.T("welcome.or")
		}
		lines = append(lines, line{label, address(a, port)})
	}
	if code != "" {
		lines = append(lines, line{words.T("welcome.code"), code})
	}
	longest := 0
	for _, l := range lines {
		longest = max(longest, utf8.RuneCountInString(l.label))
	}
	var b strings.Builder
	b.WriteString(words.T("welcome.ready") + "\n\n")
	for _, l := range lines {
		gap := strings.Repeat(" ", longest-utf8.RuneCountInString(l.label)+3)
		b.WriteString("  " + l.label + gap + l.value + "\n")
	}
	b.WriteString("\n" + wrap(words.T("welcome.warning")) + wrap(words.T("welcome.home")))
	return b.String()
}

// PortInUse is the problem that another program has the port of the gate.
func PortInUse(port int) string {
	other := otherPort
	if port >= otherPort {
		other = port + 1
	}
	return wrap(words.T("welcome.port", "port", strconv.Itoa(port), "other", strconv.Itoa(other))) + fmt.Sprintf(`
    sudo mkdir -p /etc/knurlos
    echo KNURLOS_PORT=%d | sudo tee /etc/knurlos/gate.env
    sudo systemctl restart knurlos-gate
    sudo knurlos welcome
`, other)
}

func address(a netip.Addr, port int) string {
	host := a.String()
	if a.Is6() {
		host = "[" + host + "]"
	}
	if port == securePort {
		return "https://" + host
	}
	return "https://" + host + ":" + strconv.Itoa(port)
}

func wrap(text string) string {
	var b strings.Builder
	line := " "
	for word := range strings.FieldsSeq(text) {
		if utf8.RuneCountInString(line)+1+utf8.RuneCountInString(word) > width {
			b.WriteString(line + "\n")
			line = " "
		}
		line += " " + word
	}
	return b.String() + line + "\n"
}

// Check makes sure that our gate has the port, before the owner sees a code and
// an address to type it in. state is the folder with the certificate of the
// gate. Check waits a few seconds for a gate that has just started.
func Check(ctx context.Context, port int, state string) error { return check(ctx, port, state, 10) }

func check(ctx context.Context, port int, state string, tries int) (err error) {
	for i := range tries {
		if i > 0 {
			time.Sleep(400 * time.Millisecond)
		}
		if err = meet(ctx, port, state); !errors.Is(err, ErrNoGate) {
			return err
		}
	}
	return err
}

func meet(ctx context.Context, port int, state string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	// Our certificate is not signed by others, so we compare it with the file.
	// The handshake proves that the other side has the key of it.
	d := tls.Dialer{Config: &tls.Config{InsecureSkipVerify: true}}
	c, err := d.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if errors.Is(err, syscall.ECONNREFUSED) {
		return ErrNoGate
	} else if err != nil {
		return ErrPortInUse
	}
	defer c.Close()
	b, err := os.ReadFile(filepath.Join(state, "cert.pem"))
	if errors.Is(err, fs.ErrNotExist) {
		return ErrPortInUse // our gate never had a visitor
	} else if err != nil {
		return err
	}
	own, _ := pem.Decode(b)
	shown := c.(*tls.Conn).ConnectionState().PeerCertificates
	if own == nil || len(shown) == 0 || !bytes.Equal(own.Bytes, shown[0].Raw) {
		return ErrPortInUse
	}
	return nil
}

// PortSetting reads KNURLOS_PORT from the file that systemd gives to the gate.
// It is empty if the owner did not set it.
func PortSetting(file string) (value string, err error) {
	b, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	for line := range strings.Lines(string(b)) {
		if name, text, ok := strings.Cut(line, "="); ok && strings.TrimSpace(name) == "KNURLOS_PORT" {
			value = strings.Trim(strings.TrimSpace(text), `"'`)
		}
	}
	return value, nil
}

type card struct {
	name  string
	flags net.Flags
	addrs []netip.Addr
}

// HomeAddresses are the addresses that a phone at home can open.
func HomeAddresses() ([]netip.Addr, error) {
	all, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var cards []card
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
	return homeAddresses(cards), nil
}

// inside are network cards that exist only in the server, for containers and
// virtual machines.
var inside = []string{"docker", "br-", "veth", "virbr", "podman", "cni", "lxc"}

func homeAddresses(cards []card) []netip.Addr {
	var v4, private, others []netip.Addr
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
				private = append(private, a)
			default:
				others = append(others, a)
			}
		}
	}
	switch {
	case len(v4) > 0:
		return v4[:min(len(v4), addrsMax)]
	case len(private) > 0:
		return private[:1]
	}
	return others[:min(len(others), 1)]
}

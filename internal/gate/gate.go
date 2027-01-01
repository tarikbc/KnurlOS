// Package gate is the only part with network ports. It has the certificate,
// keeps the internet out, and sends each request to the panel through a local
// socket. It cannot read the data of the panel.
package gate

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/tarikbc/KnurlOS/internal/address"
	"github.com/tarikbc/KnurlOS/internal/unit"
	"github.com/tarikbc/KnurlOS/words"
)

const (
	headerTime = 10 * time.Second
	idleTime   = 2 * time.Minute
	stopTime   = 4 * time.Second
)

// Config says where the gate finds things. Port is for HTTPS. PlainPort only
// sends people to HTTPS. In RunDir the panel finds the socket for the safe address.
type Config struct {
	StateDir, RunDir, PanelSocket string
	Port, PlainPort               int
	Address                       address.Config // its folder is StateDir
}

type gate struct {
	secure, plain net.Listener // plain is nil when its port is in use
	certs         *certificates
	address       *address.Address
	delivery      *Delivery
	run           string
	proxy         http.Handler
	allowed       func(netip.Addr) bool
}

// Run serves until ctx ends.
func Run(ctx context.Context, cfg Config) error {
	g, err := newGate(cfg)
	if err != nil {
		return err
	}
	return g.serve(ctx)
}

func newGate(cfg Config) (*gate, error) {
	if cfg.StateDir == "" {
		return nil, errors.New("the gate needs STATE_DIRECTORY, which systemd sets")
	}
	cfg.Address.Dir = cfg.StateDir
	g := &gate{
		certs:   &certificates{dir: cfg.StateDir, now: time.Now},
		address: address.New(cfg.Address),
		run:     cfg.RunDir,
		proxy:   newProxy(cfg.PanelSocket),
		allowed: allowedNow,
	}
	var err error
	g.delivery, err = newDelivery(cfg.StateDir, func() string { return g.address.Status().Domain })
	if err != nil {
		// A bad settings file must not lock the owner out of the panel.
		slog.Warn("alert settings unavailable")
	}
	if g.secure, err = net.Listen("tcp", ":"+strconv.Itoa(cfg.Port)); err != nil {
		return nil, fmt.Errorf("port %d does not open: %w", cfg.Port, err)
	}
	if g.plain, err = net.Listen("tcp", ":"+strconv.Itoa(cfg.PlainPort)); err != nil {
		g.plain = nil
		slog.Warn("addresses with http:// do not work, only https://", "port", cfg.PlainPort, "error", err)
	}
	return g, nil
}

func (g *gate) serve(ctx context.Context) error {
	quiet := log.New(noHandshakes{}, "", 0)
	secure := &http.Server{
		Handler: g.proxy, ErrorLog: quiet, ReadHeaderTimeout: headerTime, IdleTimeout: idleTime,
		TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: g.certificate},
	}
	servers := []*http.Server{secure}
	ended := make(chan error, 2)
	defer g.secure.Close()
	if g.plain != nil {
		defer g.plain.Close()
		port := g.secure.Addr().(*net.TCPAddr).Port
		plain := &http.Server{Handler: toSecure(port), ErrorLog: quiet, ReadHeaderTimeout: headerTime, IdleTimeout: idleTime}
		servers = append(servers, plain)
		go func() { ended <- plain.Serve(&homeOnly{g.plain, g.allowed}) }()
	}
	if _, err := g.certs.get(nil); err != nil { // now, so that the first visitor does not wait
		return err
	}
	go func() { ended <- secure.ServeTLS(&homeOnly{g.secure, g.allowed}, "", "") }()
	work, stop := context.WithCancel(ctx)
	if g.delivery != nil {
		defer g.delivery.close()
		go g.delivery.signal.Run(work)
	}
	worked := make(chan struct{})
	go func() { g.address.Run(work); close(worked) }()
	defer func() { // it deletes its proof at the company of the domain, if there is one
		stop()
		select {
		case <-worked:
		case <-time.After(stopTime):
		}
	}()
	if control := g.control(); control != nil {
		servers = append(servers, control)
	}
	if err := unit.Ready(); err != nil {
		slog.Warn("systemd does not hear us", "error", err)
	}

	select {
	case err := <-ended:
		return err
	case <-ctx.Done():
	}
	last, cancel := context.WithTimeout(context.Background(), stopTime)
	defer cancel()
	for _, s := range servers {
		if s.Shutdown(last) != nil {
			s.Close()
		}
	}
	return nil
}

// certificate gives the one of the safe address for its names, and our own one for
// all others.
func (g *gate) certificate(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
	if c := g.address.Certificate(hello.ServerName); c != nil {
		return c, nil
	}
	return g.certs.get(hello)
}

// control answers the panel. Without it the gate is open, but nobody can set the
// safe address.
func (g *gate) control() *http.Server {
	err := errors.New("the gate needs RUNTIME_DIRECTORY, which systemd sets")
	var l net.Listener
	if g.run != "" {
		l, err = unit.Listen(filepath.Join(g.run, address.SocketName), 0o660)
	}
	if err != nil {
		slog.Error("the panel cannot ask for the safe address", "error", err)
		return nil
	}
	handler := address.Handler(g.address)
	if g.delivery != nil {
		handler = address.Handler(g.address, g.delivery)
	}
	s := &http.Server{Handler: handler, ReadHeaderTimeout: headerTime, IdleTimeout: idleTime}
	go s.Serve(l)
	return s
}

// homeOnly closes connections from the internet before we read or send a byte.
type homeOnly struct {
	net.Listener
	allowed func(netip.Addr) bool
}

func (l *homeOnly) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if from, ok := c.RemoteAddr().(*net.TCPAddr); ok && l.allowed(from.AddrPort().Addr().Unmap()) {
			return c, nil
		}
		c.Close()
	}
}

// noHandshakes drops the lines about handshakes that a browser stopped. Each
// certificate warning makes one, and the journal is on a small disk.
type noHandshakes struct{}

func (noHandshakes) Write(b []byte) (int, error) {
	if !bytes.Contains(b, []byte("TLS handshake error")) {
		slog.Error("the gate", "error", strings.TrimSpace(string(b)))
	}
	return len(b), nil
}

func newProxy(socket string) http.Handler {
	var down atomic.Bool // so that the journal gets one line, not one for each request
	return &httputil.ReverseProxy{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return new(net.Dialer).DialContext(ctx, "unix", socket)
			},
			DisableCompression:  true, // the panel sends compressed files as they are
			MaxIdleConnsPerHost: 16,
			IdleConnTimeout:     idleTime / 2, // before the panel closes it
		},
		// Rewrite starts without the forwarding headers of the visitor.
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(&url.URL{Scheme: "http", Host: "panel"})
			r.Out.Host = r.In.Host
			from, _ := netip.ParseAddrPort(r.In.RemoteAddr)
			r.Out.Header.Set("X-Forwarded-For", from.Addr().Unmap().String())
		},
		ModifyResponse: func(*http.Response) error {
			down.Store(false)
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() == nil && !down.Swap(true) {
				slog.Error("the panel does not answer", "error", err)
			}
			panelDown(w, r)
		},
		ErrorLog: log.New(noHandshakes{}, "", 0),
	}
}

var downPage = template.Must(template.New("").Parse(`<!doctype html>
<html lang="en">
<meta charset="utf-8">
<meta name="viewport" content="width=device-width">
<meta name="color-scheme" content="light dark">
<title>{{.Title}}</title>
<style>
body { max-width: 26rem; margin: 20vh auto; padding: 0 1.5rem; font: 1.0625rem/1.5 system-ui, sans-serif }
h1 { font-size: 1.5rem; font-weight: 600; line-height: 1.25 }
</style>
<h1>{{.Title}}</h1>
<p>{{.Lead}}</p>
</html>
`))

func panelDown(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	if strings.HasPrefix(r.URL.Path, "/api/") {
		h.Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		io.WriteString(w, `{"error":"panel_down"}`+"\n")
		return
	}
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; frame-ancestors 'none'")
	w.WriteHeader(http.StatusBadGateway)
	downPage.Execute(w, struct{ Title, Lead string }{words.T("gate.down.title"), words.T("gate.down.lead")})
}

// toSecure sends each request to the same address with HTTPS.
func toSecure(port int) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host == "" {
			http.Error(w, "no host", http.StatusBadRequest)
			return
		}
		w.Header().Set("Location", secureAddress(r.Host, port, r.URL.RequestURI()))
		w.WriteHeader(http.StatusPermanentRedirect)
	})
}

func secureAddress(host string, port int, rest string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	if port != 443 {
		host = net.JoinHostPort(host, strconv.Itoa(port))
	} else if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if !strings.HasPrefix(rest, "/") {
		rest = "/"
	}
	return "https://" + host + rest
}

package gate

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

type fakePanel struct {
	path   string
	server *http.Server
}

// startPanel answers on the socket as the panel does it.
func (p *fakePanel) start(t *testing.T, h http.HandlerFunc) {
	t.Helper()
	l, err := net.Listen("unix", p.path)
	if err != nil {
		t.Fatal(err)
	}
	p.server = &http.Server{Handler: h}
	go p.server.Serve(l)
	t.Cleanup(func() { p.server.Close() })
}

type visitor struct {
	*http.Client
	secure, plain string // the addresses of the gate
	end           chan error
	stop          context.CancelFunc
}

func open(t *testing.T, change func(*gate)) (*visitor, *fakePanel) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "knurlos") // the path of a socket must be short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	p := &fakePanel{path: filepath.Join(dir, "panel.sock")}
	g, err := newGate(Config{StateDir: dir, PanelSocket: p.path})
	if err != nil {
		t.Fatal(err)
	}
	if change != nil {
		change(g)
	}
	ctx, stop := context.WithCancel(context.Background())
	v := &visitor{end: make(chan error, 1), stop: stop}
	go func() { v.end <- g.serve(ctx) }()
	t.Cleanup(stop)
	at := func(l net.Listener) string {
		return "127.0.0.1:" + strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
	}
	v.secure, v.plain = at(g.secure), at(g.plain)
	v.Client = &http.Client{
		Timeout:       5 * time.Second,
		Transport:     &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, ForceAttemptHTTP2: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	t.Cleanup(v.CloseIdleConnections)
	return v, p
}

func (v *visitor) get(t *testing.T, url string, headers ...string) (*http.Response, string) {
	t.Helper()
	r, err := http.NewRequest("GET", url, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range headers {
		k, val, _ := strings.Cut(h, ": ")
		if k == "Host" {
			r.Host = val
		} else {
			r.Header.Add(k, val)
		}
	}
	a, err := v.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Body.Close()
	b, err := io.ReadAll(a.Body)
	if err != nil {
		t.Fatal(err)
	}
	return a, string(b)
}

func TestInternetIsClosed(t *testing.T) {
	asked := make(chan netip.Addr, 10)
	v, p := open(t, func(g *gate) { g.allowed = func(a netip.Addr) bool { asked <- a; return false } })
	p.start(t, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "secret") })
	for _, address := range []string{v.secure, v.plain} {
		c, err := net.Dial("tcp", address)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		fmt.Fprint(c, "GET / HTTP/1.1\r\nHost: x\r\n\r\n")
		c.SetReadDeadline(time.Now().Add(2 * time.Second))
		b, err := io.ReadAll(c)
		if ne, ok := err.(net.Error); ok && ne.Timeout() {
			t.Error("the connection stays open")
		}
		if len(b) != 0 {
			t.Errorf("it answers %q", b)
		}
	}
	if a := <-asked; a.String() != "127.0.0.1" {
		t.Errorf("asked for %v", a)
	}
}

func TestVisitorCannotSetAddress(t *testing.T) {
	v, p := open(t, nil)
	var got http.Header
	p.start(t, func(_ http.ResponseWriter, r *http.Request) { got = r.Header.Clone() })
	for _, extra := range []string{"X-A: b", "Connection: X-Forwarded-For"} {
		if strings.HasPrefix(extra, "Connection") { // only HTTP/1.1 has this header
			v.Transport = &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
		}
		v.get(t, "https://"+v.secure+"/api/state", "X-Forwarded-For: 1.2.3.4", "X-Forwarded-For: 5.6.7.8", "Forwarded: for=1.2.3.4", "X-Forwarded-Host: evil.example", extra)
		if a := got.Values("X-Forwarded-For"); len(a) != 1 || a[0] != "127.0.0.1" {
			t.Errorf("the panel reads %q", a)
		}
		if got.Get("Forwarded") != "" || got.Get("X-Forwarded-Host") != "" {
			t.Errorf("the panel reads %v", got)
		}
	}
}

func TestHostIsKept(t *testing.T) {
	v, p := open(t, nil)
	p.start(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, r.Host+" "+r.URL.String()) })
	if _, body := v.get(t, "https://"+v.secure+"/a%2Fb?c=d&e", "Host: nas.local:8443"); body != "nas.local:8443 /a%2Fb?c=d&e" {
		t.Fatal(body)
	}
}

// The files of the panel are compressed already, and the gate must not touch them.
func TestCompressedFilesPass(t *testing.T) {
	v, p := open(t, nil)
	var asked string
	p.start(t, func(w http.ResponseWriter, r *http.Request) {
		asked = r.Header.Get("Accept-Encoding")
		w.Header().Set("Content-Encoding", "gzip")
		io.WriteString(w, "packed")
	})
	a, body := v.get(t, "https://"+v.secure+"/", "Accept-Encoding: gzip")
	if asked != "gzip" || body != "packed" || a.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("asked %q, body %q, %v", asked, body, a.Header)
	}
	v.get(t, "https://"+v.secure+"/", "Accept-Encoding: identity")
	if asked != "identity" {
		t.Fatalf("asked %q", asked)
	}
}

func TestPanelDown(t *testing.T) {
	v, p := open(t, nil)
	hello := func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, r.Method) }
	p.start(t, hello)
	if a, _ := v.get(t, "https://"+v.secure+"/"); a.StatusCode != 200 {
		t.Fatal(a.Status)
	}
	p.server.Close()
	a, body := v.get(t, "https://"+v.secure+"/")
	if a.StatusCode != 502 || !strings.Contains(body, "The panel does not answer") || !strings.Contains(body, "Your files and apps do not need it. Try again in a minute.") {
		t.Fatalf("%s %s", a.Status, body)
	}
	if strings.Contains(body, "<script") || !strings.HasPrefix(a.Header.Get("Content-Type"), "text/html") || a.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("%v %s", a.Header, body)
	}
	a, body = v.get(t, "https://"+v.secure+"/api/state")
	if a.StatusCode != 502 || body != `{"error":"panel_down"}`+"\n" || a.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("%s %s", a.Status, body)
	}
	p.start(t, hello)
	// A first request that changes something must also find the new panel.
	r, err := v.Post("https://"+v.secure+"/api/signin", "application/json", strings.NewReader("{}"))
	if err != nil || r.StatusCode != 200 {
		t.Fatalf("after the new start of the panel: %v, %v", r, err)
	}
}

func TestPanelDownIsOneLineInTheLog(t *testing.T) {
	var log bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	defer slog.SetDefault(old)
	v, _ := open(t, nil)
	for range 5 {
		v.get(t, "https://"+v.secure+"/")
	}
	if n := strings.Count(log.String(), "\n"); n != 1 {
		t.Fatalf("%d lines: %s", n, log.String())
	}
}

func TestPlainGoesToSecure(t *testing.T) {
	v, p := open(t, nil)
	p.start(t, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "secret") })
	_, port, _ := net.SplitHostPort(v.secure)
	for host, want := range map[string]string{
		"nas.local":         "https://nas.local:" + port + "/x?y",
		"nas.local:80":      "https://nas.local:" + port + "/x?y",
		"[fd00::1]:80":      "https://[fd00::1]:" + port + "/x?y",
		"[fd00::1]":         "https://[fd00::1]:" + port + "/x?y",
		"192.168.0.23:8080": "https://192.168.0.23:" + port + "/x?y",
	} {
		a, body := v.get(t, "http://"+v.plain+"/x?y", "Host: "+host)
		if a.StatusCode != 308 || a.Header.Get("Location") != want || strings.Contains(body, "secret") {
			t.Errorf("%s: %s to %q, want %q", host, a.Status, a.Header.Get("Location"), want)
		}
	}
}

func TestSecureAddress(t *testing.T) {
	if got := secureAddress("nas.local", 443, "/x?y"); got != "https://nas.local/x?y" {
		t.Error(got)
	}
	if got := secureAddress("nas.local", 443, "*"); got != "https://nas.local/" {
		t.Error(got)
	}
	if got := secureAddress("nas.local", 443, "//evil.example/"); got != "https://nas.local//evil.example/" {
		t.Error(got)
	}
}

func TestPortInUse(t *testing.T) {
	l, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	port := l.Addr().(*net.TCPAddr).Port
	err = Run(t.Context(), Config{StateDir: t.TempDir(), PanelSocket: "x", Port: port})
	if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("port %d ", port)) {
		t.Fatal(err)
	}

	// Without the port for plain HTTP the gate still works.
	g, err := newGate(Config{StateDir: t.TempDir(), PanelSocket: "x", PlainPort: port})
	if err != nil || g.plain != nil {
		t.Fatalf("%v, %v", g, err)
	}
	ctx, stop := context.WithCancel(t.Context())
	end := make(chan error, 1)
	go func() { end <- g.serve(ctx) }()
	c, err := tls.Dial("tcp", g.secure.Addr().String(), &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	stop()
	if err := <-end; err != nil {
		t.Fatal(err)
	}
}

func TestOldTLSIsRefused(t *testing.T) {
	v, _ := open(t, nil)
	c, err := tls.Dial("tcp", v.secure, &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS10, MaxVersion: tls.VersionTLS11})
	if err == nil {
		c.Close()
		t.Fatal("TLS 1.1 works")
	}
}

func TestNoHSTS(t *testing.T) {
	v, p := open(t, nil)
	p.start(t, func(http.ResponseWriter, *http.Request) {})
	for _, u := range []string{"https://" + v.secure + "/", "http://" + v.plain + "/"} {
		if a, _ := v.get(t, u); a.Header.Get("Strict-Transport-Security") != "" {
			t.Errorf("%s: %v", u, a.Header)
		}
	}
}

func TestStopIsClean(t *testing.T) {
	v, p := open(t, nil)
	started := make(chan bool)
	p.start(t, func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		time.Sleep(200 * time.Millisecond)
		io.WriteString(w, "done")
	})
	answer := make(chan string, 1)
	go func() {
		a, err := v.Get("https://" + v.secure + "/")
		if err != nil {
			answer <- err.Error()
			return
		}
		b, _ := io.ReadAll(a.Body)
		answer <- string(b)
	}()
	<-started
	v.stop()
	if got := <-answer; got != "done" {
		t.Fatal(got)
	}
	select {
	case err := <-v.end:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("it does not stop")
	}
}

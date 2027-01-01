// Package address tests the safe address with a real (small) certificate company,
// a real DNS server, and a stand-in for the company that has the domain.
package address

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/letsencrypt/pebble/v2/ca"
	"github.com/letsencrypt/pebble/v2/db"
	"github.com/letsencrypt/pebble/v2/va"
	"github.com/letsencrypt/pebble/v2/wfe"
	"github.com/miekg/dns"

	"github.com/tarikbc/KnurlOS/internal/address"
)

func TestMain(m *testing.M) {
	os.Setenv("PEBBLE_VA_NOSLEEP", "1")
	os.Exit(m.Run())
}

const (
	goodToken = "good-token-4711"
	weakToken = "weak-token-4711" // cannot read the domain
	domain    = "nas.example.net"
)

// record is how the API of Cloudflare shows a record.
type record struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Name    string `json:"name"`
	Content string `json:"content"`
	TTL     int    `json:"ttl"`
	Proxied bool   `json:"proxied"`
}

// company is the stand-in for Cloudflare. Its DNS server knows its records.
type company struct {
	mu      sync.Mutex
	zones   []string
	records []record
	last    int
	calls   []string
	down    int  // a status for all calls
	offline bool // no connection at all
	slow    bool // its DNS server does not show new records
	hides   bool // the router takes addresses of a home network out of each answer
	proofs  int  // the most proof records at one moment
	proof   string
}

func (c *company) RoundTrip(r *http.Request) (*http.Response, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if r.URL.Host != "api.cloudflare.com" || r.URL.Scheme != "https" {
		return nil, fmt.Errorf("a call to %s", r.URL)
	}
	c.calls = append(c.calls, r.Method+" "+strings.TrimPrefix(r.URL.RequestURI(), "/client/v4"))
	if c.offline {
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: fmt.Errorf("network is unreachable")}
	}
	w := httptest.NewRecorder()
	c.answer(w, r)
	a := w.Result()
	a.Request = r
	return a, nil
}

func (c *company) answer(w http.ResponseWriter, r *http.Request) {
	fail := func(status, code int, text string) {
		w.WriteHeader(status)
		fmt.Fprintf(w, `{"success":false,"errors":[{"code":%d,"message":%q}],"messages":[],"result":null}`, code, text)
	}
	good := func(result any, n int) {
		json.NewEncoder(w).Encode(map[string]any{"success": true, "errors": []any{}, "messages": []any{}, "result": result,
			"result_info": map[string]int{"page": 1, "per_page": 100, "count": n, "total_count": n}})
	}
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	path := strings.Split(strings.TrimPrefix(r.URL.Path, "/client/v4/"), "/")
	q := r.URL.Query()
	switch {
	case c.down != 0:
		fail(c.down, 0, "down")
		return
	case token == weakToken:
		fail(403, 10000, "Authentication error")
		return
	case token != goodToken:
		fail(403, 9109, "Invalid access token")
		return
	}
	if len(path) == 1 && path[0] == "zones" {
		zones := []map[string]string{}
		for i, z := range c.zones {
			if q.Get("name") == "" || q.Get("name") == z {
				zones = append(zones, map[string]string{"id": fmt.Sprint("zone", i), "name": z})
			}
		}
		good(zones, len(zones))
		return
	}
	var i int
	if len(path) < 3 || path[2] != "dns_records" {
		fail(404, 7003, "no route")
		return
	}
	fmt.Sscanf(path[1], "zone%d", &i)
	zone := c.zones[i]
	var in record
	if r.Body != nil {
		json.NewDecoder(r.Body).Decode(&in)
	}
	if in.Name != "" && in.Name != zone && !strings.HasSuffix(in.Name, "."+zone) {
		in.Name = strings.TrimSuffix(in.Name+"."+zone, ".")
		in.Name = strings.Replace(in.Name, "@.", "", 1)
	}
	at := slices.IndexFunc(c.records, func(x record) bool { return len(path) == 4 && x.ID == path[3] })
	switch {
	case len(path) == 4 && at < 0:
		fail(404, 81044, "Record does not exist.")
	case r.Method == http.MethodGet:
		found := []record{}
		for _, x := range c.records {
			if (x.Name == zone || strings.HasSuffix(x.Name, "."+zone)) &&
				(q.Get("name") == "" || strings.TrimSuffix(q.Get("name"), ".") == x.Name) && (q.Get("type") == "" || q.Get("type") == x.Type) &&
				(q.Get("content.exact") == "" || q.Get("content.exact") == x.Content) && strings.Contains(x.Content, q.Get("content.contains")) {
				found = append(found, x)
			}
		}
		good(found, len(found))
	case r.Method == http.MethodPost:
		for _, x := range c.records {
			if x.Name == in.Name && x.Type == in.Type && x.Content == in.Content {
				fail(400, 81058, "An identical record already exists.")
				return
			} else if x.Name == in.Name && in.Type != "TXT" && (x.Type == "CNAME" || in.Type == "CNAME") {
				fail(400, 81053, "An A, AAAA, or CNAME record with that host already exists.")
				return
			}
		}
		if in.TTL != 1 && (in.TTL < 60 || in.TTL > 86400) {
			fail(400, 9021, "Invalid TTL.")
			return
		}
		c.last++
		in.ID = fmt.Sprint("r", c.last)
		c.records = append(c.records, in)
		c.count()
		good(in, 1)
	case r.Method == http.MethodPatch && c.records[at].Proxied:
		fail(400, 9003, "Target "+in.Content+" is not allowed for a proxied record.")
	case r.Method == http.MethodPatch:
		c.records[at].Content = in.Content
		good(c.records[at], 1)
	case r.Method == http.MethodDelete:
		gone := c.records[at]
		c.records = slices.Delete(c.records, at, at+1)
		good(map[string]string{"id": gone.ID}, 1)
	}
}

func (c *company) count() {
	n := 0
	for _, x := range c.records {
		if x.Type == "TXT" && x.Name == "_acme-challenge."+domain {
			n++
		}
	}
	c.proofs = max(c.proofs, n)
}

// add writes a record as the owner does it by hand.
func (c *company) add(kind, name, content string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.last++
	c.records = append(c.records, record{ID: fmt.Sprint("r", c.last), Type: kind, Name: name, Content: content, TTL: 300})
}

// all gives the records in a form that is easy to compare.
func (c *company) all() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var lines []string
	for _, x := range c.records {
		lines = append(lines, x.Name+" "+x.Type+" "+x.Content)
	}
	slices.Sort(lines)
	return strings.Join(lines, ", ")
}

func (c *company) set(change func(*company)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	change(c)
}

func (c *company) count0() (n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.calls)
}

// ServeDNS answers for the domain.
func (c *company) ServeDNS(w dns.ResponseWriter, q *dns.Msg) {
	c.mu.Lock()
	defer c.mu.Unlock()
	a := new(dns.Msg)
	a.SetReply(q)
	a.Authoritative = true
	name := strings.ToLower(strings.TrimSuffix(q.Question[0].Name, "."))
	known := false
	for _, x := range c.records {
		if x.Name != name || c.slow {
			continue
		}
		known = true
		head := dns.RR_Header{Name: q.Question[0].Name, Class: dns.ClassINET, Ttl: uint32(x.TTL)}
		switch {
		case x.Type == "A" && q.Question[0].Qtype == dns.TypeA && !c.hides:
			head.Rrtype = dns.TypeA
			ip := net.ParseIP(x.Content)
			if x.Proxied {
				ip = net.IPv4(104, 16, 0, 1) // the company answers in place of the server
			}
			a.Answer = append(a.Answer, &dns.A{Hdr: head, A: ip})
		case x.Type == "TXT" && q.Question[0].Qtype == dns.TypeTXT:
			head.Rrtype = dns.TypeTXT
			a.Answer = append(a.Answer, &dns.TXT{Hdr: head, Txt: []string{strings.Trim(x.Content, `"`)}})
		}
	}
	if !known {
		a.Rcode = dns.RcodeNameError
	}
	w.WriteMsg(a)
}

// startDNS gives the address of the DNS server.
func (c *company) startDNS(t *testing.T) string {
	t.Helper()
	// A free UDP port may already have a TCP listener. DNS needs both.
	var p net.PacketConn
	var l net.Listener
	for attempt := 0; ; attempt++ {
		var err error
		p, err = net.ListenPacket("udp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		l, err = net.Listen("tcp", p.LocalAddr().String())
		if err == nil {
			break
		}
		p.Close()
		if !errors.Is(err, syscall.EADDRINUSE) || attempt >= 4 {
			t.Fatal(err)
		}
	}
	for _, s := range []*dns.Server{{PacketConn: p, Handler: c}, {Listener: l, Handler: c}} {
		go s.ActivateAndServe()
		t.Cleanup(func() { s.Shutdown() })
	}
	return p.LocalAddr().String()
}

// startCA starts a small certificate company. life is how long a certificate is good.
func startCA(t *testing.T, resolver string, life time.Duration, before func(http.Handler) http.Handler) string {
	t.Helper()
	quiet := log.New(io.Discard, "", 0)
	store := db.NewMemoryStore()
	profiles := map[string]ca.Profile{"default": {Description: "test", ValidityPeriod: uint64(life / time.Second)}}
	front := wfe.New(quiet, store, va.New(quiet, 5002, 5001, false, resolver, store),
		ca.New(quiet, store, "", "ecdsa", 0, 1, profiles), []string{"test"}, false, false, 1, 1)
	h := front.Handler()
	if before != nil {
		h = before(h)
	}
	s := httptest.NewTLSServer(h)
	t.Cleanup(s.Close)
	return s.URL + "/dir"
}

// rig is a server with its safe address, and all that it talks to.
type rig struct {
	*address.Address
	t       *testing.T
	company *company
	cfg     address.Config

	mu    sync.Mutex
	own   address.Own
	later time.Duration // how much the clock of the server is ahead
	stop  context.CancelFunc
	ended chan struct{}
}

func (r *rig) set(change func(*rig)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	change(r)
}

func start(t *testing.T, change func(*rig)) *rig {
	t.Helper()
	c := &company{zones: []string{"example.net"}}
	resolver := c.startDNS(t)
	r := &rig{t: t, company: c, own: address.Own{
		Home: netip.MustParseAddr("192.168.1.20"), Private: netip.MustParseAddr("100.101.102.103"), Network: "Tailscale",
	}}
	r.cfg = address.Config{
		Dir:     t.TempDir(),
		Company: c,
		Issuer:  &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}, // the small company made its own
		Servers: func(context.Context, string) ([]string, error) { return []string{resolver}, nil },
		Own: func() address.Own {
			r.mu.Lock()
			defer r.mu.Unlock()
			return r.own
		},
		Now: func() time.Time {
			r.mu.Lock()
			defer r.mu.Unlock()
			return time.Now().Add(r.later)
		},
		Look: 20 * time.Millisecond, Ask: 10 * time.Millisecond, Patience: 2 * time.Second,
	}
	if change != nil {
		change(r)
	}
	if r.cfg.Directory == "" {
		r.cfg.Directory = startCA(t, resolver, 90*24*time.Hour, nil)
	}
	r.run()
	t.Cleanup(func() { r.stop(); <-r.ended })
	return r
}

// run starts the gate's part. again is a new start of the server.
func (r *rig) run() {
	r.t.Helper()
	r.Address = address.New(r.cfg)
	ctx, stop := context.WithCancel(context.Background())
	r.stop, r.ended = stop, make(chan struct{})
	go func(a *address.Address, ended chan struct{}) {
		a.Run(ctx)
		close(ended)
	}(r.Address, r.ended)
}

func (r *rig) again() {
	r.t.Helper()
	r.stop()
	<-r.ended
	r.run()
}

func (r *rig) setUp(change func(*address.Setting)) {
	r.t.Helper()
	s := address.Setting{Domain: domain, Token: goodToken, Reach: "private"}
	if change != nil {
		change(&s)
	}
	if err := r.Set(r.t.Context(), s); err != nil {
		r.t.Fatal(err)
	}
}

// until waits for a state, and gives it.
func (r *rig) until(what string, good func(address.Status) bool) address.Status {
	r.t.Helper()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		s := r.Status()
		if good(s) {
			return s
		}
		if time.Now().After(end) {
			r.t.Fatalf("not %s: %+v\nrecords: %s", what, s, r.company.all())
		}
	}
}

func (r *rig) done() address.Status {
	r.t.Helper()
	return r.until("done", func(s address.Status) bool { return s.Step == "done" && !s.Until.IsZero() && s.Problem == "" })
}

func (r *rig) problem(name string) address.Status {
	r.t.Helper()
	return r.until(name, func(s address.Status) bool { return s.Problem == name })
}

// callsIn gives the calls to the company that the function made.
func (r *rig) callsIn(do func()) []string {
	from := r.company.count0()
	do()
	r.company.mu.Lock()
	defer r.company.mu.Unlock()
	return slices.Clone(r.company.calls[from:])
}

// resolver gives the DNS server again, for a second certificate company.
func (r *rig) resolver() string {
	all, _ := r.cfg.Servers(r.t.Context(), "example.net")
	return all[0]
}

// safeBuffer keeps text from more than one part at the same time.
type safeBuffer struct {
	mu   sync.Mutex
	text strings.Builder
}

func (b *safeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.text.Write(p)
}

func (b *safeBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.text.String()
}

// copied keeps a copy of an answer.
type copied struct {
	http.ResponseWriter
	to io.Writer
}

func (c *copied) Write(p []byte) (int, error) {
	c.to.Write(p)
	return c.ResponseWriter.Write(p)
}

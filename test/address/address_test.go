package address

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tarikbc/KnurlOS/internal/address"
	"github.com/tarikbc/KnurlOS/internal/judge"
)

const both = "home.nas.example.net A 192.168.1.20, nas.example.net A 100.101.102.103"

func TestWholeWay(t *testing.T) {
	t.Parallel()
	r := start(t, nil)
	if s := r.Status(); s.Domain != "" || s.Step != "" || !s.Private || s.Network != "Tailscale" {
		t.Fatalf("before: %+v", s)
	}
	if r.Certificate(domain) != nil {
		t.Fatal("a certificate from nowhere")
	}
	var steps []string
	r.setUp(nil)
	s := r.until("done", func(s address.Status) bool {
		if s.Step != "" && !slices.Contains(steps, s.Step) {
			steps = append(steps, s.Step)
		}
		return s.Step == "done" && !s.Until.IsZero()
	})
	// A fast step can be over before the test looks.
	all := []string{"token", "name", "seen", "proof", "done"}
	if !slices.IsSortedFunc(steps, func(a, b string) int { return slices.Index(all, a) - slices.Index(all, b) }) || !slices.Contains(steps, "proof") {
		t.Errorf("steps: %q", steps)
	}
	if s.Domain != domain || s.Reach != "private" || s.Problem != "" || s.Lost != "" || time.Until(s.Until) < 89*24*time.Hour {
		t.Errorf("%+v", s)
	}
	if got := r.company.all(); got != both {
		t.Errorf("records: %s\nwant:    %s", got, both)
	}

	// A real connection with each name, as a browser does it.
	l, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{GetCertificate: func(h *tls.ClientHelloInfo) (*tls.Certificate, error) {
		if c := r.Certificate(h.ServerName); c != nil {
			return c, nil
		}
		return nil, errors.New("no certificate for " + h.ServerName)
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() { c.(*tls.Conn).Handshake(); c.Close() }()
		}
	}()
	c := r.Certificate(domain)
	if c == nil || len(c.Certificate) < 2 {
		t.Fatalf("the certificate has no chain: %+v", c)
	}
	above, err := x509.ParseCertificate(c.Certificate[1])
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(above)
	for name, good := range map[string]bool{
		domain: true, "home." + domain: true, "NAS.example.net": true, "photos." + domain: true,
		"a.b." + domain: false, "example.net": false, "other.example.net": false, "": false,
	} {
		if got := r.Certificate(name) != nil; got != good {
			t.Errorf("a certificate for %q: %v", name, got)
		}
		if good {
			if c, err := tls.Dial("tcp", l.Addr().String(), &tls.Config{ServerName: name, RootCAs: pool}); err != nil {
				t.Errorf("%s: %v", name, err)
			} else {
				c.Close()
			}
		}
	}
}

func TestTwoValuesOneName(t *testing.T) {
	t.Parallel()
	r := start(t, nil)
	r.setUp(nil)
	r.done()
	if r.company.proofs != 2 {
		t.Errorf("%d proof records at the same time, and a certificate for two names needs 2", r.company.proofs)
	}
}

// The records are deleted also when the company says no.
func TestProofFails(t *testing.T) {
	t.Parallel()
	r := start(t, func(r *rig) {
		resolver := (&company{}).startDNS(t) // Let's Encrypt asks here, and finds nothing
		r.cfg.Directory = startCA(t, resolver, time.Hour, nil)
	})
	r.setUp(nil)
	s := r.problem("proof_failed")
	if s.Step != "proof" || s.Detail == "" || s.Next.Sub(time.Now()) < 59*time.Minute {
		t.Errorf("%+v", s)
	}
	r.until("clean", func(address.Status) bool { return r.company.all() == both })
	if r.Certificate(domain) != nil {
		t.Error("a certificate")
	}
}

func TestRecordOfSomebodyElse(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ kind, content string }{
		{"A", "203.0.113.9"}, {"AAAA", "2001:db8::9"}, {"CNAME", "shop.example.org"},
	} {
		t.Run(c.kind, func(t *testing.T) {
			r := start(t, nil)
			r.company.add(c.kind, domain, c.content)
			r.company.set(func(x *company) { x.records[0].Proxied = true }) // as the dashboard does it
			r.company.add("TXT", domain, `"a note"`)
			before := r.company.all()
			r.setUp(nil)
			s := r.problem("name_taken")
			if s.To != c.content || s.Step != "name" {
				t.Errorf("%+v", s)
			}
			if got := r.company.all(); got != before {
				t.Errorf("changed without a question: %s", got)
			}
			if calls := r.callsIn(func() { time.Sleep(100 * time.Millisecond) }); len(calls) > 0 {
				t.Errorf("it does not wait for the owner: %q", calls)
			}
			if err := r.Again(t.Context(), s.Revision); err != nil {
				t.Fatal(err)
			}
			r.done()
			if got := r.company.all(); got != both+`, nas.example.net TXT "a note"` {
				t.Errorf("records: %s", got)
			}
		})
	}
	t.Run("the same address", func(t *testing.T) { // after a new installation of this server
		r := start(t, nil)
		r.company.add("A", domain, "100.101.102.103")
		r.setUp(nil)
		s := r.until("conflict or setup", func(s address.Status) bool { return s.Problem != "" || s.Step == "done" })
		if s.Problem != "name_taken" {
			t.Error("adopted an existing record without asking")
		}
		r.Stop(t.Context())
		if r.company.all() != "nas.example.net A 100.101.102.103" {
			t.Fatal("deleted an existing record")
		}
	})
}

func TestToken(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		token, problem string
		zone           string
	}{
		{"wrong-token", "token_wrong", "example.net"},
		{weakToken, "token_weak", "example.net"},
		{goodToken, "zone_missing", "example.org"},
		{goodToken, "zone_missing", "ample.net"}, // ends with the same letters
	} {
		t.Run(c.problem+" "+c.zone, func(t *testing.T) {
			r := start(t, func(r *rig) { r.company.zones = []string{c.zone} })
			r.setUp(func(s *address.Setting) { s.Token = c.token })
			if s := r.problem(c.problem); s.Step != "token" || !s.Next.IsZero() {
				t.Errorf("%+v", s)
			}
			if calls := r.callsIn(func() { time.Sleep(100 * time.Millisecond) }); len(calls) > 0 {
				t.Errorf("it tries again without the owner: %q", calls)
			}
			r.company.set(func(c *company) { c.zones = []string{"example.net"} })
			r.setUp(nil) // another token
			r.done()
		})
	}
}

func TestZoneOfALongName(t *testing.T) {
	t.Parallel()
	r := start(t, func(r *rig) { r.company.zones = []string{"co.uk", "other.org", "example.co.uk"} })
	r.setUp(func(s *address.Setting) { s.Domain = "nas.home.example.co.uk" })
	r.done()
	if got := r.company.all(); got != "home.nas.home.example.co.uk A 192.168.1.20, nas.home.example.co.uk A 100.101.102.103" {
		t.Errorf("records: %s", got)
	}
}

func TestSettingIsNotGood(t *testing.T) {
	t.Parallel()
	r := start(t, nil)
	for _, c := range []struct {
		s    address.Setting
		want error
	}{
		{address.Setting{Domain: "nas", Token: goodToken, Reach: "home"}, address.ErrDomain},
		{address.Setting{Domain: "", Token: goodToken, Reach: "home"}, address.ErrDomain},
		{address.Setting{Domain: "nas..example.net", Token: goodToken, Reach: "home"}, address.ErrDomain},
		{address.Setting{Domain: "my nas.example.net", Token: goodToken, Reach: "home"}, address.ErrDomain},
		{address.Setting{Domain: "*.example.net", Token: goodToken, Reach: "home"}, address.ErrDomain},
		{address.Setting{Domain: "192.168.1.20", Token: goodToken, Reach: "home"}, address.ErrDomain},
		{address.Setting{Domain: "năs.example.net", Token: goodToken, Reach: "home"}, address.ErrDomain},
		{address.Setting{Domain: strings.Repeat("a", 64) + ".example.net", Token: goodToken, Reach: "home"}, address.ErrDomain},
		{address.Setting{Domain: domain, Token: " ", Reach: "home"}, address.ErrToken},
		{address.Setting{Domain: domain, Token: "two\nlines", Reach: "home"}, address.ErrToken},
		{address.Setting{Domain: domain, Token: goodToken, Reach: "everywhere"}, address.ErrReach},
	} {
		if err := r.Set(t.Context(), c.s); !errors.Is(err, c.want) {
			t.Errorf("%q, %q, %q: %v, want %v", c.s.Domain, c.s.Token, c.s.Reach, err, c.want)
		}
	}
	r.set(func(r *rig) { r.own.Private, r.own.Network = netip.Addr{}, "" })
	if err := r.Set(t.Context(), address.Setting{Domain: domain, Token: goodToken, Reach: "private"}); !errors.Is(err, address.ErrReach) {
		t.Errorf("there is no private network: %v", err)
	}
	if s := r.Status(); s.Domain != "" {
		t.Errorf("%+v", s)
	}
	// What people copy from the bar of a browser is good.
	if err := r.Set(t.Context(), address.Setting{Domain: " https://NAS.Example.net/ ", Token: " " + goodToken + "\n", Reach: "home"}); err != nil {
		t.Fatal(err)
	}
	if s := r.done(); s.Domain != domain {
		t.Errorf("%+v", s)
	}
	if got := r.company.all(); got != "home.nas.example.net A 192.168.1.20, nas.example.net A 192.168.1.20" {
		t.Errorf("records: %s", got)
	}
}

func TestRenewAtOneThird(t *testing.T) {
	t.Parallel()
	day := 24 * time.Hour
	for _, c := range []struct{ life, left time.Duration }{{90 * day, 30 * day}, {45 * day, 15 * day}, {6 * day, 2 * day}} {
		r := start(t, func(r *rig) {
			r.cfg.Directory = startCA(t, r.resolver(), c.life, nil)
		})
		r.setUp(nil)
		first := r.done().Until
		r.set(func(r *rig) { r.later = c.life - c.left - time.Hour })
		time.Sleep(100 * time.Millisecond)
		if now := r.Status().Until; !now.Equal(first) {
			t.Errorf("life %s: a new one too early", c.life)
		}
		old := r.Certificate(domain)
		r.set(func(r *rig) { r.later = c.life - c.left + time.Hour })
		if old == nil {
			t.Fatal("no certificate before the end")
		}
		r.until("renewed", func(s address.Status) bool { return s.Until.After(first) && s.Step == "done" })
		if now := r.Certificate(domain); now == nil || bytes.Equal(now.Certificate[0], old.Certificate[0]) {
			t.Errorf("life %s: the new one is not in use", c.life)
		}
		r.until("clean", func(address.Status) bool { return r.company.all() == both })
	}
}

func TestWaitAfterFailure(t *testing.T) {
	t.Parallel()
	var closed bool
	r := start(t, func(r *rig) {
		r.cfg.Directory = startCA(t, r.resolver(), 90*24*time.Hour, func(h http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
				r.mu.Lock()
				down := closed
				r.mu.Unlock()
				if down {
					http.Error(w, "closed", http.StatusServiceUnavailable)
					return
				}
				h.ServeHTTP(w, q)
			})
		})
	})
	r.setUp(nil)
	until := r.done().Until
	old := r.Certificate(domain)
	later := 61 * 24 * time.Hour
	r.set(func(r *rig) { closed, r.later = true, later })
	for _, wait := range []time.Duration{1, 2, 4, 8, 16, 24, 24} {
		s := r.until("waiting", func(s address.Status) bool {
			return s.Problem == "acme_down" && s.Next.After(time.Now().Add(later))
		})
		if got := s.Next.Sub(time.Now().Add(later)); got < wait*time.Hour-time.Minute || got > wait*time.Hour+time.Minute {
			t.Errorf("the next try comes in %s, want %d h", got, wait)
		}
		if s.Step != "done" || !s.Until.Equal(until) || r.Certificate(domain) != old {
			t.Errorf("the old certificate is not in use: %+v", s)
		}
		if wait == 4 { // a new start does not ask again at once
			r.again()
			time.Sleep(50 * time.Millisecond)
			if now := r.Status(); !now.Next.Equal(s.Next) || now.Problem != s.Problem {
				t.Errorf("after a new start: %+v, before: %+v", now, s)
			}
			old = r.Certificate(domain)
		}
		later += wait*time.Hour + time.Minute
		r.set(func(r *rig) { r.later = later })
	}
	r.set(func(*rig) { closed = false })
	if err := r.Again(t.Context(), ""); err != nil { // the owner does not want to wait
		t.Fatal(err)
	}
	r.until("renewed", func(s address.Status) bool { return s.Until.After(until) && s.Problem == "" && s.Next.IsZero() })
}

func TestTooManyTries(t *testing.T) {
	t.Parallel()
	r := start(t, func(r *rig) {
		r.cfg.Directory = startCA(t, r.resolver(), time.Hour, func(h http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
				if q.URL.Path == "/order-plz" {
					w.Header().Set("Retry-After", "10800")
					w.Header().Set("Content-Type", "application/problem+json")
					w.WriteHeader(http.StatusTooManyRequests)
					io.WriteString(w, `{"type":"urn:ietf:params:acme:error:rateLimited","detail":"too many certificates"}`)
					return
				}
				h.ServeHTTP(w, q)
			})
		})
	})
	r.setUp(nil)
	if s := r.problem("limit"); time.Until(s.Next) < 179*time.Minute || time.Until(s.Next) > 181*time.Minute {
		t.Errorf("%+v", s)
	}
}

func TestNoAnswer(t *testing.T) {
	t.Parallel()
	r := start(t, nil)
	r.company.set(func(c *company) { c.offline = true })
	r.setUp(nil)
	r.problem("no_internet")
	r.company.set(func(c *company) { c.offline, c.down = false, 502 })
	r.Again(t.Context(), "")
	r.problem("dns_down")
	r.company.set(func(c *company) { c.down = 429 })
	r.Again(t.Context(), "")
	r.problem("limit")
	r.company.set(func(c *company) { c.down = 400 })
	r.Again(t.Context(), "")
	if s := r.problem("dns_refused"); s.Detail != "down" || !s.Next.IsZero() {
		t.Errorf("%+v", s)
	}
	r.company.set(func(c *company) { c.down, c.slow = 0, true })
	r.Again(t.Context(), "")
	if s := r.problem("name_not_seen"); s.Step != "proof" {
		t.Errorf("%+v", s)
	}
	r.company.set(func(c *company) { c.slow = false })
	r.Again(t.Context(), "")
	r.done()
}

// Some routers answer all DNS questions of the house, and take the addresses of a
// home network out of the answer. The name is right, so this must not stop us.
func TestRouterHidesTheName(t *testing.T) {
	t.Parallel()
	r := start(t, func(r *rig) { r.company.hides = true })
	r.setUp(nil)
	r.done()
}

// The server started with a clock in another year, and then the clock was corrected.
func TestClockJumps(t *testing.T) {
	t.Parallel()
	r := start(t, func(r *rig) { r.later = 4 * 365 * 24 * time.Hour })
	r.company.set(func(c *company) { c.offline = true })
	r.setUp(nil)
	r.problem("no_internet")
	r.company.set(func(c *company) { c.offline = false })
	r.set(func(r *rig) { r.later = 0 })
	r.done()
}

func TestAddressChanges(t *testing.T) {
	t.Parallel()
	r := start(t, nil)
	r.setUp(nil)
	r.done()
	if calls := r.callsIn(func() { time.Sleep(200 * time.Millisecond) }); len(calls) > 0 {
		t.Errorf("nothing changed, and it asked: %q", calls)
	}
	r.set(func(r *rig) { r.own.Home = netip.MustParseAddr("192.168.1.77") })
	r.until("the new one", func(address.Status) bool {
		return r.company.all() == "home.nas.example.net A 192.168.1.77, nas.example.net A 100.101.102.103"
	})
	// The internet is away at the moment of the change.
	r.company.set(func(c *company) { c.offline = true })
	r.set(func(r *rig) { r.own.Private = netip.MustParseAddr("100.64.0.9") })
	s := r.until("lost", func(s address.Status) bool { return s.Lost == "no_internet" })
	if s.Problem != "" || s.Step != "done" {
		t.Errorf("%+v", s)
	}
	r.company.set(func(c *company) { c.offline = false })
	r.set(func(r *rig) { r.later += 2 * time.Minute })
	r.until("the new one", func(s address.Status) bool {
		return s.Lost == "" && r.company.all() == "home.nas.example.net A 192.168.1.77, nas.example.net A 100.64.0.9"
	})
	// The owner put something else there. It stays.
	r.company.set(func(c *company) {
		for i := range c.records {
			c.records[i].Content = "203.0.113.5"
		}
	})
	r.set(func(r *rig) { r.own.Home = netip.MustParseAddr("192.168.1.78") })
	r.until("taken", func(s address.Status) bool { return s.Lost == "name_taken" && s.To == "203.0.113.5" })
	if got := r.company.all(); strings.Contains(got, "192.168.1.78") {
		t.Errorf("records: %s", got)
	}
}

func TestReachGoesAway(t *testing.T) {
	t.Parallel()
	r := start(t, nil)
	r.setUp(nil)
	r.done()
	r.set(func(r *rig) { r.own.Private, r.own.Network = netip.Addr{}, "" })
	s := r.until("lost", func(s address.Status) bool { return s.Lost == "network" })
	if s.Network != "Tailscale" || s.Private {
		t.Errorf("%+v", s)
	}
	if got := r.company.all(); got != both {
		t.Errorf("records: %s", got)
	}
	r.again() // it still knows the name of the network
	if s := r.until("lost", func(s address.Status) bool { return s.Lost == "network" }); s.Network != "Tailscale" {
		t.Errorf("%+v", s)
	}
	r.set(func(r *rig) { r.own.Private, r.own.Network = netip.MustParseAddr("100.101.102.103"), "Tailscale" })
	r.until("back", func(s address.Status) bool { return s.Lost == "" })
}

func TestTokenStaysHere(t *testing.T) {
	t.Parallel()
	var journal safeBuffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&journal, nil)))
	defer slog.SetDefault(old)
	r := start(t, nil)
	// The control socket, with each kind of answer.
	dir, err := os.MkdirTemp("/tmp", "knurlos")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	l, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	var answers safeBuffer
	h := address.Handler(r.Address)
	s := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { h.ServeHTTP(&copied{w, &answers}, q) })}
	go s.Serve(l)
	defer s.Close()
	panel := address.At(l.Addr().String())

	set := func(token string) error {
		return panel.Set(t.Context(), address.Setting{Domain: domain, Token: token, Reach: "home"})
	}
	if err := set("bad token"); !errors.Is(err, address.ErrToken) || strings.Contains(err.Error(), "bad token") {
		t.Errorf("%v", err)
	}
	if err := panel.Set(t.Context(), address.Setting{Domain: "x", Token: goodToken, Reach: "home"}); !errors.Is(err, address.ErrDomain) {
		t.Errorf("%v", err)
	}
	if err := set("wrong-token"); err != nil {
		t.Fatal(err)
	}
	r.problem("token_wrong")
	r.company.set(func(c *company) { c.down = 500 })
	if err := set(goodToken); err != nil {
		t.Fatal(err)
	}
	r.problem("dns_down")
	r.company.set(func(c *company) { c.down = 0 })
	if err := panel.Again(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	r.done()
	if s, err := panel.Status(t.Context()); err != nil || s.Domain != domain || s.Step != "done" || s.Until.IsZero() {
		t.Errorf("%+v, %v", s, err)
	}
	for where, text := range map[string]string{"the log": journal.String(), "an answer": answers.String()} {
		for _, token := range []string{goodToken, "wrong-token", "bad token"} {
			if strings.Contains(text, token) {
				t.Errorf("the token is in %s:\n%s", where, text)
			}
		}
	}
	files, _ := os.ReadDir(r.cfg.Dir)
	found := false
	for _, f := range files {
		i, err := f.Info()
		if err != nil || i.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v, %v", f.Name(), i.Mode(), err)
		}
		b, _ := os.ReadFile(filepath.Join(r.cfg.Dir, f.Name()))
		found = found || bytes.Contains(b, []byte(goodToken))
	}
	if !found || len(files) < 3 {
		t.Errorf("after a new start the server needs the setting, the account and the certificate: %v", files)
	}
	// A power cut can leave a file that has no name yet.
	half := filepath.Join(r.cfg.Dir, ".new-123")
	if err := os.WriteFile(half, []byte(goodToken), 0o600); err != nil {
		t.Fatal(err)
	}
	address.New(r.cfg)
	if _, err := os.Stat(half); err == nil {
		t.Error("a part of an old file is still there, with the token")
	}
	// It goes away with the address.
	left, err := panel.Stop(t.Context())
	if err != nil || len(left) > 0 {
		t.Errorf("%q, %v", left, err)
	}
	if got := r.company.all(); got != "" {
		t.Errorf("records: %s", got)
	}
	files, _ = os.ReadDir(r.cfg.Dir)
	for _, f := range files {
		if b, _ := os.ReadFile(filepath.Join(r.cfg.Dir, f.Name())); bytes.Contains(b, []byte(goodToken)) {
			t.Errorf("the token is still in %s", f.Name())
		}
	}
	if s := r.Status(); s.Domain != "" || s.Step != "" || r.Certificate(domain) != nil {
		t.Errorf("%+v", s)
	}
	s.Close()
	if _, err := panel.Status(t.Context()); err == nil {
		t.Error("no gate, and no error")
	}
}

// If the company cannot be asked, the address ends here and the owner gets to
// know what is left there.
func TestStopWithoutInternet(t *testing.T) {
	t.Parallel()
	r := start(t, nil)
	r.setUp(nil)
	r.done()
	r.company.set(func(c *company) { c.offline = true })
	left, err := r.Stop(t.Context())
	if err != nil || !slices.Equal(left, []string{"home." + domain, domain}) {
		t.Errorf("%q, %v", left, err)
	}
	if s := r.Status(); s.Domain != "" || r.Certificate(domain) != nil {
		t.Errorf("%+v", s)
	}
	r.company.set(func(c *company) { c.offline = false })
	r.again()
	if s := r.Status(); s.Domain != "" {
		t.Errorf("it is back after a new start: %+v", s)
	}
	// The same name again needs no new certificate: the company gives only 5 in a week.
	r.setUp(nil)
	// We stopped with no internet. The server must ask before claiming these names again.
	occupied := r.problem("name_taken")
	if err := r.Again(t.Context(), occupied.Revision); err != nil {
		t.Fatal(err)
	}
	until := r.done().Until
	if r.company.proofs != 2 || time.Until(until) < time.Hour {
		t.Errorf("%d, %s", r.company.proofs, until)
	}
	if n := strings.Count(strings.Join(r.company.calls, "\n"), "POST "); n != 4 { // 2 names and 2 proofs, all the first time
		t.Errorf("%d new records: %q", n, r.company.calls)
	}
}

// What is not ours any more stays when the owner stops the address.
func TestStopLeavesOthers(t *testing.T) {
	t.Parallel()
	r := start(t, nil)
	r.setUp(nil)
	r.done()
	r.company.set(func(c *company) {
		for i := range c.records {
			if c.records[i].Name == domain {
				c.records[i].Content = "203.0.113.5"
			}
		}
	})
	if left, err := r.Stop(t.Context()); err != nil || len(left) > 0 {
		t.Errorf("%q, %v", left, err)
	}
	if got := r.company.all(); got != "nas.example.net A 203.0.113.5" {
		t.Errorf("records: %s", got)
	}
}

func TestPowerCutWhileSaving(t *testing.T) {
	t.Parallel()
	r := start(t, nil)
	r.setUp(nil)
	r.done()
	r.stop()
	<-r.ended
	files, _ := filepath.Glob(filepath.Join(r.cfg.Dir, "*"))
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		t.Run(filepath.Base(f), func(t *testing.T) {
			if err := os.WriteFile(f, b[:len(b)/2], 0o600); err != nil {
				t.Fatal(err)
			}
			defer os.WriteFile(f, b, 0o600)
			r := &rig{t: t, company: r.company, cfg: r.cfg, own: r.own}
			r.run()
			defer func() { r.stop(); <-r.ended }()
			if strings.Contains(f, "setting") {
				// Nobody knows the token. The owner has to set it again.
				if s := r.Status(); s.Domain != "" || r.Certificate(domain) != nil {
					t.Errorf("%+v", s)
				}
				return
			}
			r.done()
			if r.Certificate(domain) == nil {
				t.Error("no new certificate")
			}
		})
	}

	// The power went away while the proof was there.
	r.company.set(func(c *company) { c.proofs = 0 })
	r.set(func(r *rig) { r.later = 61 * 24 * time.Hour })
	hold := make(chan struct{})
	r.cfg.Directory = startCA(t, r.resolver(), 90*24*time.Hour, func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
			if strings.HasPrefix(q.URL.Path, "/chalZ/") {
				<-hold
			}
			h.ServeHTTP(w, q)
		})
	})
	r.run()
	r.until("proof", func(address.Status) bool { return strings.Count(r.company.all(), "TXT") == 2 })
	r.company.set(func(c *company) { c.offline = true }) // so that it cannot clean up
	r.stop()
	close(hold)
	<-r.ended
	r.company.set(func(c *company) { c.offline = false })
	old := r.company.all()
	r.set(func(r *rig) { r.later += 2 * time.Hour })
	r.run()
	r.until("renewed", func(s address.Status) bool {
		return s.Problem == "" && time.Until(s.Until) > 89*24*time.Hour && r.company.all() == both
	})
	if old == both {
		t.Error("the test did not leave a proof behind")
	}
}

// A new setting stops the work for the old one.
func TestSetWhileItWorks(t *testing.T) {
	t.Parallel()
	r := start(t, func(r *rig) { r.cfg.Patience = time.Minute })
	r.company.set(func(c *company) { c.slow = true })
	r.setUp(func(s *address.Setting) { s.Domain = "old.example.net" })
	r.until("seen", func(s address.Status) bool { return s.Step == "seen" })
	r.company.set(func(c *company) { c.slow = false })
	r.setUp(nil)
	r.done()
	if got := r.company.all(); got != both {
		t.Errorf("the old name is still there: %s", got)
	}
}

func TestApprovalBoundToBothNames(t *testing.T) {
	t.Parallel()
	r := start(t, nil)
	r.company.add("A", domain, "203.0.113.1")
	r.company.add("AAAA", "home."+domain, "2001:db8::23")
	r.setUp(nil)
	approved := r.problem("name_taken")
	if len(approved.Conflicts) != 2 || approved.Revision == "" {
		t.Fatal("both targets need confirmation", approved)
	}
	r.company.set(func(c *company) { c.records[0].Content = "203.0.113.8" })
	before := r.company.all()
	if err := r.Again(t.Context(), approved.Revision); err != nil {
		t.Fatal(err)
	}
	s := r.until("another check", func(s address.Status) bool { return s.Problem != "" || s.Step == "done" })
	if s.Problem != "name_taken" || before != r.company.all() {
		t.Fatal("replaced records after they changed", s, r.company.all())
	}
}

func TestStopKeepsRecreatedRecord(t *testing.T) {
	t.Parallel()
	r := start(t, nil)
	r.setUp(nil)
	r.done()
	r.company.set(func(c *company) {
		for i := range c.records {
			if c.records[i].Name == domain {
				c.records[i].ID = "replacement"
			}
		}
	})
	if _, err := r.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	if r.company.all() != "nas.example.net A 100.101.102.103" {
		t.Fatal("removed a replacement with the same address", r.company.all())
	}
}

// A completed setup on disk does not prove that the certificate still exists.
func TestBrokenCertificateWhileIssuerIsDown(t *testing.T) {
	t.Parallel()
	r := start(t, nil)
	r.setUp(nil)
	r.done()
	r.stop()
	<-r.ended
	if err := os.WriteFile(filepath.Join(r.cfg.Dir, "address.pem"), []byte("incomplete"), 0600); err != nil {
		t.Fatal(err)
	}
	r.cfg.Directory = startCA(t, r.resolver(), time.Hour, func(http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "offline", http.StatusServiceUnavailable) })
	})
	r.run()
	s := r.problem("acme_down")
	if s.Step != "done" || !s.Until.IsZero() || r.Certificate(domain) != nil {
		t.Fatal("server still claims a certificate", s)
	}
	if len(judge.Address(s, time.Now())) == 0 {
		t.Fatal("missing certificate marked healthy")
	}
}

// An issuer can return a certificate URL before the chain is readable.
// Download the same certificate again instead of placing a second order.
func TestDelayedCertificateDownload(t *testing.T) {
	// This test counts HTTP attempts. Keep Pebble's random nonce rejection
	// from adding a retry unrelated to the simulated download failure.
	t.Setenv("PEBBLE_WFE_NONCEREJECT", "0")
	for _, failures := range []int32{1, 100} {
		t.Run(fmt.Sprint(failures), func(t *testing.T) {
			var gets, finalized atomic.Int32
			r := start(t, func(r *rig) {
				r.cfg.Directory = startCA(t, r.resolver(), time.Hour, func(h http.Handler) http.Handler {
					return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
						if strings.Contains(q.URL.Path, "finalize") {
							finalized.Add(1)
						}
						if strings.HasPrefix(q.URL.Path, "/certZ/") && gets.Add(1) <= failures {
							w.Header().Set("Content-Type", "application/problem+json")
							w.WriteHeader(http.StatusNotFound)
							io.WriteString(w, `{"type":"urn:ietf:params:acme:error:malformed","detail":"Certificate not found","status":404}`)
							return
						}
						h.ServeHTTP(w, q)
					})
				})
			})
			r.setUp(nil)
			s := r.until("download", func(s address.Status) bool { return s.Problem != "" || s.Step == "done" })
			if failures == 1 && (s.Step != "done" || s.Until.IsZero() || r.Certificate(domain) == nil) {
				t.Fatal("no certificate after a temporary 404", s)
			}
			if failures > 1 && (s.Problem != "acme_down" || gets.Load() != 4) {
				t.Fatal("download failure reported as DNS failure or unbounded retry", s, gets.Load())
			}
			if finalized.Load() != 1 || gets.Load() < 2 {
				t.Fatal("extra issuance or no retry", finalized.Load(), gets.Load())
			}
		})
	}
}

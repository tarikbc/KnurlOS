package panel

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/tarikbc/KnurlOS/internal/address"
	"github.com/tarikbc/KnurlOS/internal/look"
)

// gate keeps the address, as the real gate does it.
type gate struct {
	status address.Status
	err    error
	set    []address.Setting
	again  []bool
	left   []string
	asked  int
}

func (g *gate) Status(context.Context) (address.Status, error) { g.asked++; return g.status, g.err }

func (g *gate) Set(_ context.Context, s address.Setting) error {
	g.asked++
	g.set = append(g.set, s)
	return g.err
}

func (g *gate) Again(_ context.Context, take string) error {
	g.asked++
	g.again = append(g.again, take == "approved")
	return g.err
}

func (g *gate) Stop(context.Context) ([]string, error) { g.asked++; return g.left, g.err }

func withAddress(t *testing.T) (*server, *gate, string) {
	t.Helper()
	m, g := &machine{facts: goodFacts(time.Now())}, &gate{}
	source := m.source()
	source.Address = g
	s := newServerWith(t, source).withOwner()
	return s, g, s.send("POST", "/api/signin", `{"name":"João","password":"correct horse"}`).session(t)
}

const yes = `{"password":"correct horse"}` // to stop the address

const asked = `{"domain":"nas.example.net","token":"secret-4711","reach":"home","password":"correct horse"}`

func TestAddress(t *testing.T) {
	s, g, session := withAddress(t)
	g.status = address.Status{Private: true, Network: "Tailscale"}
	a := s.send("GET", "/api/address", "", session)
	here, _ := a.body["here"].(string)
	if a.Code != 200 || a.body["private"] != true || a.body["network"] != "Tailscale" || a.body["domain"] != nil || len(here) < 16 {
		t.Fatalf("%d %s", a.Code, a.Body)
	}
	s.send("POST", "/api/address", asked, session).want(t, 204, "")
	if want := (address.Setting{Domain: "nas.example.net", Token: "secret-4711", Reach: "home"}); len(g.set) != 1 || g.set[0] != want {
		t.Errorf("%+v", g.set)
	}
	s.send("POST", "/api/address/again", `{}`, session).want(t, 204, "")
	s.send("POST", "/api/address/again", `{"take":"approved"}`, session).want(t, 403, `{"error":"signin_wrong"}`)
	s.send("POST", "/api/address/again", `{"take":"approved","password":"correct horse"}`, session).want(t, 204, "")
	if len(g.again) != 2 || g.again[0] || !g.again[1] {
		t.Errorf("%v", g.again)
	}
	s.send("POST", "/api/address/stop", yes, session).want(t, 200, `{"left":[]}`)
	g.left = []string{"nas.example.net"}
	s.send("POST", "/api/address/stop", yes, session).want(t, 200, `{"left":["nas.example.net"]}`)
}

// Somebody with an open page, but without the password, cannot move or end the address.
func TestAddressNeedsThePassword(t *testing.T) {
	for path, good := range map[string]string{"/api/address": asked, "/api/address/stop": yes} {
		s, g, session := withAddress(t)
		wrong := strings.Replace(good, "correct horse", "wrong horse", 1)
		for range 5 {
			s.send("POST", path, wrong, session).want(t, 403, `{"error":"signin_wrong"}`)
		}
		if a := s.send("POST", path, good, session); a.Code != 429 {
			t.Errorf("%s does not count the wrong tries: %d %s", path, a.Code, a.Body)
		}
		if g.asked != 0 {
			t.Errorf("%s reached the gate", path)
		}
	}
}

func TestAddressProblems(t *testing.T) {
	s, g, session := withAddress(t)
	for _, c := range []struct {
		err    error
		status int
		name   string
	}{
		{address.ErrDomain, 400, "domain_wrong"}, {address.ErrToken, 400, "token_form"}, {address.ErrReach, 409, "no_network"},
		{address.ErrNone, 409, "no_address"}, {errors.New("the gate: no such file"), 503, "gate_down"},
	} {
		g.err = c.err
		want := `{"error":"` + c.name + `"}`
		s.send("POST", "/api/address", asked, session).want(t, c.status, want)
		s.send("POST", "/api/address/again", `{}`, session).want(t, c.status, want)
		s.send("POST", "/api/address/stop", yes, session).want(t, c.status, want)
	}
	s.send("GET", "/api/address", "", session).want(t, 503, `{"error":"gate_down"}`)
}

func TestAddressIsOnlyForTheOwner(t *testing.T) {
	s, g, _ := withAddress(t)
	g.status.Domain = "nas.example.net"
	db, err := sql.Open("sqlite", s.file)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("INSERT INTO person (name, name_key, role, password, created) SELECT 'Ana', 'ana', 'family', password, 0 FROM person"); err != nil {
		t.Fatal(err)
	}
	family := s.send("POST", "/api/signin", `{"name":"Ana","password":"correct horse"}`).session(t)
	for _, call := range []struct{ method, path, body string }{
		{"GET", "/api/address", ""}, {"POST", "/api/address", asked}, {"POST", "/api/address/again", `{}`}, {"POST", "/api/address/stop", yes},
	} {
		s.send(call.method, call.path, call.body).want(t, 401, `{"error":"signin_needed"}`)
		s.send(call.method, call.path, call.body, family).want(t, 403, `{"error":"not_owner"}`)
	}
	if g.asked != 0 {
		t.Error("somebody without rights reached the gate")
	}
}

// The browser asks the new address if this server is there. It can do this
// without a session, because the browser has none for the new address.
func TestHere(t *testing.T) {
	s, _, session := withAddress(t)
	here := s.send("GET", "/api/address", "", session).body["here"].(string)
	a := s.send("GET", "/api/address/here", "", "Origin: https://192.168.1.20")
	a.want(t, 200, `{"here":"`+here+`"}`)
	if a.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Errorf("%v", a.Header())
	}
	a = s.send("GET", "/api/address", "", session, "Origin: https://192.168.1.20")
	if a.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Error("another page can read the address")
	}
	other, _, session := withAddress(t)
	if other.send("GET", "/api/address", "", session).body["here"] == here {
		t.Error("two servers have the same mark")
	}
}

// Only the page of the owner may ask the new address, and no other address.
func TestPageMayAskTheAddress(t *testing.T) {
	s, g, session := withAddress(t)
	source := Source{Address: g}
	h := Handler(s.store, s.limit, source, fstest.MapFS{"index.html": {Data: []byte("page")}, "a/1/app.js": {Data: []byte("x")}})
	policy := func(path, host string, headers ...string) string {
		r := httptest.NewRequest("GET", "https://nas.local"+path, nil)
		r.Host = host
		for _, x := range headers {
			k, v, _ := strings.Cut(x, ": ")
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		_, rest, _ := strings.Cut(w.Header().Get("Content-Security-Policy"), "connect-src ")
		got, _, _ := strings.Cut(rest, ";")
		return got
	}
	if got := policy("/", "192.168.1.20", session); got != "'self'" {
		t.Errorf("without an address: %q", got)
	}
	g.status.Domain = "nas.example.net"
	for _, c := range []struct{ path, host, session, want string }{
		{"/", "192.168.1.20", session, "'self' https://nas.example.net https://home.nas.example.net"},
		{"/", "192.168.1.20:8443", session, "'self' https://nas.example.net:8443 https://home.nas.example.net:8443"},
		{"/", "[fd00::1]:8443", session, "'self' https://nas.example.net:8443 https://home.nas.example.net:8443"},
		{"/", "192.168.1.20:84; script-src *", session, "'self' https://nas.example.net https://home.nas.example.net"},
		{"/", "192.168.1.20", "", "'self'"},
		{"/a/1/app.js", "192.168.1.20", session, "'self'"},
	} {
		var headers []string
		if c.session != "" {
			headers = append(headers, c.session)
		}
		if got := policy(c.path, c.host, headers...); got != c.want {
			t.Errorf("%s at %s: %q, want %q", c.path, c.host, got, c.want)
		}
	}
	g.err = errors.New("no gate")
	if got := policy("/", "192.168.1.20", session); got != "'self'" {
		t.Errorf("without the gate: %q", got)
	}
}

func TestServerKnowsTheAddress(t *testing.T) {
	s, g, session := withAddress(t)
	read := func() (v struct {
		Address  *address.Status
		Findings []struct {
			Key    string
			Values map[string]string
		}
	}) {
		t.Helper()
		if err := json.Unmarshal(s.send("GET", "/api/server", "", session).Body.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	if v := read(); v.Address == nil || v.Address.Domain != "" || len(v.Findings) != 0 {
		t.Errorf("%+v", v)
	}
	g.status = address.Status{Domain: "nas.example.net", Step: "done", Until: time.Now().Add(1000 * time.Hour), Lost: "network", Network: "Meshnet"}
	if v := read(); v.Address.Domain != "nas.example.net" || len(v.Findings) != 1 || v.Findings[0].Key != "address.unreachable" {
		t.Errorf("%+v", v)
	}
	g.err = errors.New("no gate")
	if v := read(); v.Address != nil || len(v.Findings) != 1 || v.Findings[0].Key != "unseen" || v.Findings[0].Values["what"] != "address" {
		t.Errorf("%+v", v)
	}
}

func TestTokenIsNotInTheLog(t *testing.T) {
	log := logged(t)
	s, g, session := withAddress(t)
	g.err = errors.New("the gate: broken")
	s.send("POST", "/api/address", asked, session).want(t, http.StatusServiceUnavailable, `{"error":"gate_down"}`)
	s.store.Close()
	s.send("POST", "/api/address", asked, session).want(t, 500, `{"error":"internal"}`)
	if !strings.Contains(log.String(), "/api/address") {
		t.Errorf("the fault is not in the log: %q", log)
	}
	for _, secret := range []string{"secret-4711", "correct horse"} {
		if strings.Contains(log.String(), secret) {
			t.Errorf("%q is in the log", secret)
		}
	}
}

type waitingGate struct {
	*gate
	started chan struct{}
}

func (g *waitingGate) Status(ctx context.Context) (address.Status, error) {
	close(g.started)
	return address.Status{}, nil
}

func TestGateAndDisksStartTogether(t *testing.T) {
	started := make(chan struct{})
	src := Source{Address: &waitingGate{&gate{}, started}, Look: func(ctx context.Context) (look.Facts, error) {
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Error("the gate had to wait for the disks")
		}
		return goodFacts(time.Now()), nil
	}}
	s := newServerWith(t, src).withOwner()
	session := s.send("POST", "/api/signin", `{"name":"João","password":"correct horse"}`).session(t)
	if a := s.send("GET", "/api/server", "", session); a.Code != 200 {
		t.Fatal(a.Code)
	}
}

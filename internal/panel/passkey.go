package panel

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/tarikbc/KnurlOS/internal/passkey"
	"github.com/tarikbc/KnurlOS/internal/people"
	"rsc.io/qr"
)

// A registration belongs to the session that proved the password. A sign-in
// has no session. In both cases the full origin stays fixed for the two calls.
type ceremony struct{ origin, domain, session string }
type pending struct {
	ceremony
	expires time.Time
}
type challenges struct {
	mu      sync.Mutex
	waiting map[string]pending
}

func (c *challenges) issue(o ceremony, now time.Time) []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.waiting == nil {
		c.waiting = make(map[string]pending)
	}
	for id, entry := range c.waiting {
		if !now.Before(entry.expires) {
			delete(c.waiting, id)
		}
	}
	if len(c.waiting) >= 1024 {
		return nil
	}
	b := make([]byte, 32)
	rand.Read(b)
	c.waiting[string(b)] = pending{o, now.Add(2 * time.Minute)}
	return b
}

func (c *challenges) accept(id []byte, o ceremony, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.waiting[string(id)]
	delete(c.waiting, string(id))
	return ok && o == entry.ceremony && now.Before(entry.expires)
}

func (a *api) deviceRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /api/phone", a.owner(a.phone))
	m.HandleFunc("GET /api/devices", a.owner(a.devices))
	m.HandleFunc("POST /api/devices/remove", a.owner(a.removeDevice))
	m.HandleFunc("GET /api/passkey", a.available)
	m.HandleFunc("POST /api/passkey/add", a.owner(a.startDevice))
	m.HandleFunc("POST /api/passkey/register", a.owner(a.saveDevice))
	m.HandleFunc("POST /api/passkey/start", a.startDevice)
	m.HandleFunc("POST /api/passkey/signin", a.deviceSignIn)
}

// safeName never uses a forwarded host or a caller-supplied domain.
func (a *api) safeName(r *http.Request) string {
	s, err := a.watch.addressNow(r.Context())
	if err != nil || s.Step != "done" || !a.store.Now().Before(s.Until) {
		return ""
	}
	return s.Domain
}

func (a *api) origin(r *http.Request) ceremony {
	u, err := url.Parse("https://" + r.Host)
	if err != nil || u.Host != r.Host {
		return ceremony{}
	}
	name := a.safeName(r)
	if name == "" || u.Hostname() != name && u.Hostname() != "home."+name {
		return ceremony{}
	}
	return ceremony{origin: u.String(), domain: name}
}

func (a *api) available(w http.ResponseWriter, r *http.Request) {
	send(w, 200, map[string]bool{"available": a.origin(r).domain != ""})
}

func (a *api) phone(w http.ResponseWriter, r *http.Request) {
	domain := a.safeName(r)
	if domain == "" {
		fail(w, r, people.ErrNotKnown)
		return
	}
	u := url.URL{Scheme: "https", Host: r.Host, Path: "/"}
	port := u.Port()
	u.Host = domain
	if port != "" && port != "443" {
		u.Host += ":" + port
	}
	code, err := qr.Encode(u.String(), qr.M)
	if err != nil {
		fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(code.PNG())
}

func (a *api) devices(w http.ResponseWriter, r *http.Request) {
	p, _, err := a.who(r)
	if err != nil || p == nil {
		fail(w, r, people.ErrNoSession)
		return
	}
	devices, err := a.store.Devices(r.Context(), *p)
	if err != nil {
		fail(w, r, err)
		return
	}
	send(w, 200, devices)
}

func (a *api) removeDevice(w http.ResponseWriter, r *http.Request) {
	var in struct{ ID []byte }
	if !read(w, r, &in) {
		return
	}
	p, _, err := a.who(r)
	if err != nil || p == nil {
		fail(w, r, people.ErrNoSession)
		return
	}
	if err := a.store.RemovePasskey(r.Context(), *p, in.ID); err != nil {
		fail(w, r, err)
		return
	}
	send(w, 204, nil)
}

// The device gets an opaque, stable user handle, never a name as an ID.
func handle(p people.Person, domain string) []byte {
	h := sha256.Sum256(fmt.Appendf(nil, "%s/%d", domain, p.ID))
	return h[:]
}

func (a *api) startDevice(w http.ResponseWriter, r *http.Request) {
	var in struct{ Password string }
	if !read(w, r, &in) {
		return
	}
	o := a.origin(r)
	if o.domain == "" {
		fail(w, r, people.ErrWrongSignIn)
		return
	}
	answer := map[string]any{"domain": o.domain}
	if r.URL.Path == "/api/passkey/add" {
		p, token, err := a.who(r)
		if err != nil || p == nil {
			fail(w, r, people.ErrNoSession)
			return
		}
		if !a.samePerson(w, r, in.Password) {
			return
		}
		o.session = token
		answer["user"] = handle(*p, o.domain)
		devices, err := a.store.Devices(r.Context(), *p)
		if err != nil {
			fail(w, r, err)
			return
		}
		var exclude [][]byte
		for _, d := range devices {
			if d.Domain == o.domain {
				exclude = append(exclude, d.ID)
			}
		}
		answer["exclude"] = exclude
	}
	challenge := a.pending.issue(o, a.store.Now())
	if challenge == nil {
		send(w, 429, failure{Error: "wait", Seconds: 120})
		return
	}
	answer["challenge"] = challenge
	send(w, 200, answer)
}

func (a *api) saveDevice(w http.ResponseWriter, r *http.Request) {
	var in struct {
		passkey.Registration
		Challenge []byte
		Name      string
	}
	if !read(w, r, &in) {
		return
	}
	p, token, err := a.who(r)
	if err != nil || p == nil {
		fail(w, r, people.ErrNoSession)
		return
	}
	o := a.origin(r)
	o.session = token
	if !a.pending.accept(in.Challenge, o, a.store.Now()) {
		fail(w, r, people.ErrWrongSignIn)
		return
	}
	k, err := passkey.Register(in.Registration, passkey.Want{Challenge: in.Challenge, Origin: o.origin, Domain: o.domain})
	if err != nil {
		fail(w, r, people.ErrWrongSignIn)
		return
	}
	if err = a.store.AddPasskey(r.Context(), *p, o.domain, in.Name, k); err != nil {
		fail(w, r, err)
		return
	}
	send(w, 204, nil)
}

func (a *api) deviceSignIn(w http.ResponseWriter, r *http.Request) {
	var in struct {
		passkey.Assertion
		Challenge, User []byte
	}
	if !read(w, r, &in) {
		return
	}
	giveBack, ok := take(w, r, a.limit)
	if !ok {
		return
	}
	o := a.origin(r)
	if !a.pending.accept(in.Challenge, o, a.store.Now()) {
		fail(w, r, people.ErrWrongSignIn)
		return
	}
	k, p, err := a.store.Passkey(r.Context(), o.domain, in.ID)
	if err != nil {
		fail(w, r, err)
		return
	}
	count, err := passkey.Check(in.Assertion, k, passkey.Want{Challenge: in.Challenge, Origin: o.origin, Domain: o.domain})
	if err != nil || !bytes.Equal(in.User, handle(p, o.domain)) {
		fail(w, r, people.ErrWrongSignIn)
		return
	}
	if err = a.store.UsedPasskey(r.Context(), p, k, count); err != nil {
		fail(w, r, err)
		return
	}
	giveBack()
	a.enter(w, r, http.StatusOK, p)
}

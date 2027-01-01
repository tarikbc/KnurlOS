package panel

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"testing"
	"time"
)

func TestPasskeyChallenge(t *testing.T) {
	s, g, session := withAddress(t)
	g.status.Domain = "nas.example.net"
	g.status.Step = "done"
	g.status.Until = time.Now().Add(time.Hour)
	host := "nas.example.net:8443"
	h := s.Handler
	s.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { r.Host = host; h.ServeHTTP(w, r) })
	start := "/api/passkey/start"
	add := "/api/passkey/add"
	finish := "/api/passkey/signin"
	s.send("POST", add, yes).want(t, 401, `{"error":"signin_needed"}`)
	s.send("POST", add, `{"password":"wrong"}`, session).want(t, 403, `{"error":"signin_wrong"}`)
	s.send("POST", add, yes, session, "Sec-Fetch-Site: cross-site").want(t, 403, `{"error":"other_page"}`)
	challenge := func() string {
		a := s.send("POST", start, "{}")
		text, _ := a.body["challenge"].(string)
		b, err := base64.StdEncoding.DecodeString(text)
		if err != nil || len(b) != 32 || a.body["domain"] != "nas.example.net" {
			t.Fatalf("bad challenge: %d %s", a.Code, a.Body)
		}
		return text
	}
	c := challenge()
	body := fmt.Sprintf(`{"challenge":%q,"id":"YWJj"}`, c)
	for range 2 {
		s.send("POST", finish, body).want(t, 403, `{"error":"signin_wrong"}`)
	}
	host = "home.nas.example.net"
	if challenge() == c {
		t.Fatal("challenge reused")
	}
	for _, host = range []string{"127.0.0.1", "nas.example.net.invalid", "app.nas.example.net"} {
		if s.send("POST", start, "{}").Code == 200 {
			t.Fatal(host)
		}
	}
}
func TestOneUse(t *testing.T) {
	var pending challenges
	now := time.Now()
	o := ceremony{origin: "https://nas.example.net", domain: "nas.example.net"}
	first := pending.issue(o, now)
	if !pending.accept(first, o, now) || pending.accept(first, o, now) {
		t.Fatal("one use")
	}
	for _, other := range []ceremony{{origin: "https://home.nas.example.net", domain: o.domain}, {origin: o.origin, domain: o.domain, session: "other"}} {
		if pending.accept(pending.issue(o, now), other, now) {
			t.Fatal("another origin or session")
		}
	}
	first = pending.issue(o, now)
	for range 1023 {
		if len(pending.issue(o, now)) != 32 {
			t.Fatal("full too soon")
		}
	}
	if pending.issue(o, now) != nil {
		t.Fatal("more than 1024")
	}
	later := now.Add(2 * time.Minute)
	if pending.accept(first, o, later) || len(pending.issue(o, later)) != 32 {
		t.Fatal("expiry")
	}
}

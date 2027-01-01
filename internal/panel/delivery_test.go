package panel

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/tarikbc/KnurlOS/internal/address"
	"github.com/tarikbc/KnurlOS/internal/delivery"
)

type alertGate struct {
	gate
	delivery.Service
	requests []string
	failure  error
}

func (g *alertGate) Alerts(context.Context) (delivery.Status, error) {
	return delivery.Status{PublicKey: "example", Channels: []delivery.Channel{}}, g.failure
}
func (g *alertGate) ChangeAlert(_ context.Context, op string, in delivery.Request) (delivery.Channel, error) {
	g.requests = append(g.requests, op)
	return delivery.Channel{ID: "one", Kind: "push", Destination: "masked"}, g.failure
}
func (g *alertGate) SignalStatus(context.Context) (delivery.SignalStatus, error) {
	return delivery.SignalStatus{Enabled: true}, g.failure
}
func (g *alertGate) ChangeSignal(_ context.Context, in delivery.SignalRequest) (delivery.SignalStatus, error) {
	g.requests = append(g.requests, in.Action)
	return delivery.SignalStatus{Enabled: in.Action != "stop"}, g.failure
}
func withDelivery(t *testing.T) (*server, *alertGate, string) {
	g := &alertGate{}
	s := newServerWith(t, Source{Address: g}).withOwner()
	return s, g, s.send("POST", "/api/signin", `{"name":"joão","password":"correct horse"}`).session(t)
}

func TestAlertConsent(t *testing.T) {
	s, g, session := withDelivery(t)
	for _, path := range []string{"/api/alerts", "/api/signal"} {
		s.send("GET", path, "").want(t, 401, `{"error":"signin_needed"}`)
	}
	s.send("GET", "/api/alerts", "", session).want(t, 200, `{"publicKey":"example","channels":[]}`)
	for _, action := range []string{"subscribe", "email", "test", "remove", "confirm"} {
		path := "/api/alerts/" + action
		s.send("POST", path, yes).want(t, 401, `{"error":"signin_needed"}`)
		s.send("POST", path, yes, session, "Sec-Fetch-Site: cross-site").want(t, 403, `{"error":"other_page"}`)
		if action != "confirm" {
			s.send("POST", path, `{"id":"one","password":"bad"}`, session).want(t, 403, `{"error":"signin_wrong"}`)
		}
	}
	if len(g.requests) > 0 {
		t.Fatalf("settings changed: %v", g.requests)
	}
	s.send("POST", "/api/alerts/subscribe", yes, session).want(t, 400, `{"error":"invalid_destination"}`)
	g.status = address.Status{Step: "done", Domain: "nas.example.org", Until: time.Now().Add(time.Hour)}
	previous := s.Handler
	s.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Host = "home.nas.example.org:8443"
		previous.ServeHTTP(w, r)
	})
	for _, action := range []string{"subscribe", "email", "test", "confirm", "remove"} {
		path := "/api/alerts/" + action
		body := `{"id":"one","password":"correct horse","appPassword":"secret-here","subscription":{"endpoint":"https://push.example.net/secret-here"}}`
		if action == "confirm" {
			body = `{"id":"one"}`
		}
		a := s.send("POST", path, body, session)
		if action == "remove" {
			a.want(t, 204, "")
		} else if a.Code != 200 || a.body["id"] != "one" || strings.Contains(a.Body.String(), "secret-here") {
			t.Fatal(a.Code, a.Body)
		}
	}
	if strings.Join(g.requests, ",") != "subscribe,email,test,confirm,remove" {
		t.Fatal(g.requests)
	}
	g.failure = errors.New("secret-here")
	s.send("GET", "/api/alerts", "", session).want(t, 503, `{"error":"gate_down"}`)
}

func TestSignalPrivacy(t *testing.T) {
	s, g, session := withDelivery(t)
	s.send("GET", "/api/signal", "", session).want(t, 200, `{"enabled":true}`)
	for _, action := range []string{"set", "test", "stop"} {
		value := `{"action":"` + action + `","password":"correct horse","url":"https://check.example.org/secret"}`
		s.send("POST", "/api/signal", value).want(t, 401, `{"error":"signin_needed"}`)
		s.send("POST", "/api/signal", strings.Replace(value, "correct horse", "wrong", 1), session).want(t, 403, `{"error":"signin_wrong"}`)
		a := s.send("POST", "/api/signal", value, session)
		if a.Code != 200 || strings.Contains(a.Body.String(), "secret") {
			t.Fatalf("%d %s", a.Code, a.Body)
		}
	}
	if strings.Join(g.requests, ",") != "set,test,stop" {
		t.Fatal(g.requests)
	}
}

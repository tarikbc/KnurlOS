package panel

import (
	"context"
	"encoding/json"
	"github.com/tarikbc/KnurlOS/internal/storage"
	"strings"
	"testing"
	"time"
)

func TestOwnerStorage(t *testing.T) {
	calls := 0
	s := newServerWith(t, Source{Storage: func(ctx context.Context, r storage.Request) (storage.Result, error) {
		switch r.Op {
		case "scan":
			return storage.Result{Inventory: storage.Inventory{Revision: "now"}}, nil
		case "plan":
			return storage.Result{Plan: &storage.Plan{ID: "AAAAAAAAAAAAAAAAAAAAAAAAAA", Intent: r.Intent, Actor: r.Actor, Expires: time.Now().Add(15 * time.Minute)}}, nil
		case "confirm":
			calls++
			if r.Actor != 1 || len(r.Paper) != 48 || string(r.Secret) != " sample disk phrase " || !r.Slide {
				t.Fatal("lost authorization")
			}
			return storage.Result{Job: &storage.Receipt{ID: r.ID, Phase: "running"}}, nil
		}
		return storage.Result{Error: "bad_request"}, nil
	}}).withOwner()
	post := func(path string, in any, cookie string) answer {
		b, _ := json.Marshal(in)
		return s.send("POST", "/api/storage/"+path, string(b), cookie)
	}
	s.send("GET", "/api/storage", "").want(t, 401, `{"error":"signin_needed"}`)
	cookie := s.send("POST", "/api/signin", `{"name":"joão","password":"correct horse"}`).session(t)
	s.send("POST", "/api/storage/plan", "{}", cookie, "Sec-Fetch-Site: cross-site").want(t, 403, `{"error":"other_page"}`)
	cookie2 := s.send("POST", "/api/signin", `{"name":"joão","password":"correct horse"}`).session(t)
	created := post("plan", map[string]any{"action": "create", "ids": []string{"disk"}, "revision": "now", "copies": 1}, cookie)
	if created.Code != 200 {
		t.Fatal(created.Code, created.Body)
	}
	id := created.body["id"].(string)
	idBody := map[string]any{"id": id}
	if post("paper", idBody, cookie2).Code != 409 {
		t.Fatal("other tab")
	}
	if post("authorize", idBody, cookie).Code != 409 {
		t.Fatal("no paper")
	}
	paper := post("paper", idBody, cookie)
	if paper.Code != 200 || paper.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(paper.Code)
	}
	key := paper.body["groups"].([]any)[int(paper.body["index"].(float64))-1].(string)
	if post("paper/check", map[string]any{"id": id, "group": "123"}, cookie).Code != 400 {
		t.Fatal("wrong group")
	}
	if post("paper/check", map[string]any{"id": id, "group": key}, cookie).Code != 200 {
		t.Fatal("right group")
	}
	token := post("authorize", idBody, cookie)
	if token.Code != 200 {
		t.Fatal(token.Code, token.Body)
	}
	in := map[string]any{"id": id, "token": token.body["token"], "secret": " sample disk phrase "}
	if post("confirm", in, cookie).Code != 400 || calls != 0 {
		t.Fatal("no slide")
	}
	in["slide"] = true
	if post("confirm", in, cookie2).Code != 409 {
		t.Fatal("other session")
	}
	for range 2 {
		a := post("confirm", in, cookie)
		if a.Code != 202 || strings.Contains(a.Body.String(), "disk phrase") || strings.Contains(a.Body.String(), key) {
			t.Fatal(a.Code)
		}
	}
	if calls != 1 {
		t.Fatal(calls)
	}
	if _, err := s.store.ResetOwner(t.Context(), s.code(), "new passphrase"); err != nil {
		t.Fatal(err)
	}
	if post("confirm", in, cookie).Code != 401 {
		t.Fatal("signed out")
	}
}
func TestStorageSessionFreshness(t *testing.T) {
	s := newServer(t).withOwner()
	now := time.Now().Truncate(time.Second)
	s.store.Now = func() time.Time { return now }
	cookie := s.send("POST", "/api/signin", `{"name":"joão","password":"correct horse"}`).session(t)
	token := strings.SplitN(cookie, "=", 2)[1]
	if !s.store.FreshSession(t.Context(), token, 15*time.Minute) {
		t.Fatal("new session")
	}
	now = now.Add(16 * time.Minute)
	if _, err := s.store.SessionPerson(t.Context(), token); err != nil {
		t.Fatal(err)
	}
	if s.store.FreshSession(t.Context(), token, 15*time.Minute) {
		t.Fatal("activity extended authorization")
	}
}

func TestStorageExpiredOwner(t *testing.T) {
	var now = time.Now().Truncate(time.Second)
	s := newServerWith(t, Source{Storage: func(ctx context.Context, r storage.Request) (storage.Result, error) {
		return storage.Result{Plan: &storage.Plan{ID: "BBBBBBBBBBBBBBBBBBBBBBBBBB", Intent: r.Intent, Expires: now.Add(15 * time.Minute)}}, nil
	}}).withOwner()
	s.store.Now = func() time.Time { return now }
	cookie := s.send("POST", "/api/signin", `{"name":"joão","password":"correct horse"}`).session(t)
	now = now.Add(16 * time.Minute)
	if a := s.send("POST", "/api/storage/plan", `{"action":"check","revision":"now","ids":["a"]}`, cookie); a.Code != 200 {
		t.Fatal(a.Code)
	}
	for range 7 {
		s.send("POST", "/api/storage/authorize", `{"id":"BBBBBBBBBBBBBBBBBBBBBBBBBB"}`, cookie).want(t, 403, `{"error":"owner_required"}`)
	}
	if a := s.send("POST", "/api/storage/authorize", `{"id":"BBBBBBBBBBBBBBBBBBBBBBBBBB","password":"correct horse"}`, cookie); a.Code != 200 {
		t.Fatal(a.Code)
	}
	s.send("POST", "/api/storage/passkey", `{"id":"else"}`, cookie).want(t, 409, `{"error":"stale"}`)
}

func TestConcurrentStorageConfirmation(t *testing.T) {
	started := make(chan struct{})
	gate := make(chan struct{})
	premature := make(chan struct{}, 1)
	s := newServerWith(t, Source{Storage: func(ctx context.Context, r storage.Request) (storage.Result, error) {
		switch r.Op {
		case "plan":
			return storage.Result{Plan: &storage.Plan{ID: "AAAAAAAAAAAAAAAAAAAAAAAAAA", Intent: r.Intent, Expires: time.Now().Add(15 * time.Minute)}}, nil
		case "confirm":
			close(started)
			<-gate
			return storage.Result{Job: &storage.Receipt{ID: r.ID, Phase: "confirmed"}}, nil
		case "job":
			premature <- struct{}{}
			return storage.Result{Error: "not_found"}, nil
		}
		return storage.Result{Error: "bad_request"}, nil
	}}).withOwner()
	cookie := s.send("POST", "/api/signin", `{"name":"joão","password":"correct horse"}`).session(t)
	plan := s.send("POST", "/api/storage/plan", `{"action":"check","revision":"a","ids":["d"]}`, cookie)
	id := plan.body["id"].(string)
	auth := s.send("POST", "/api/storage/authorize", `{"id":"`+id+`"}`, cookie)
	req := `{"id":"` + id + `","token":"` + auth.body["token"].(string) + `"}`
	answers := make(chan answer, 2)
	send := func() { answers <- s.send("POST", "/api/storage/confirm", req, cookie) }
	go send()
	<-started
	go send()
	select {
	case <-premature:
		t.Error("second tab asked for unsaved job")
	case <-time.After(100 * time.Millisecond):
	}
	close(gate)
	for range 2 {
		a := <-answers
		if a.Code != 202 || a.body["id"] != id {
			t.Fatal(a.Code)
		}
	}
}

func TestStorageSecretRate(t *testing.T) {
	attempts := 0
	s := newServerWith(t, Source{Storage: func(ctx context.Context, r storage.Request) (storage.Result, error) {
		attempts++
		return storage.Result{Error: "wrong_secret"}, nil
	}}).withOwner()
	cookie := s.send("POST", "/api/signin", `{"name":"joão","password":"correct horse"}`).session(t)
	for i := range 6 {
		res := s.send("POST", "/api/storage/preview", `{"revision":"now","ids":["disk"],"secret":"test"}`, cookie)
		if i < 5 && res.Code != 403 || i == 5 && res.Code != 429 {
			t.Fatal(i, res.Code)
		}
	}
	if attempts != 5 {
		t.Fatal(attempts)
	}
}

func TestStorageResumeConsent(t *testing.T) {
	n := 0
	s := newServerWith(t, Source{Storage: func(ctx context.Context, r storage.Request) (storage.Result, error) {
		if r.Op != "resume" || r.Intent.Revision != "rev" || !r.Slide || string(r.Next) != "another value" || r.Actor != 1 {
			t.Fatal("unbound recovery")
		}
		n++
		return storage.Result{Job: &storage.Receipt{ID: r.ID, Phase: "running"}}, nil
	}}).withOwner()
	cookie := s.send("POST", "/api/signin", `{"name":"joão","password":"correct horse"}`).session(t)
	body := `{"id":"AAAAAAAAAAAAAAAAAAAAAAAAAA","secret":"first value","next":"another value","revision":"rev","password":"correct horse","slide":true}`
	for _, test := range []struct {
		replace, with string
		status        int
	}{{"true", "false", 400}, {"correct horse", "bad", 403}} {
		if a := s.send("POST", "/api/storage/resume", strings.Replace(body, test.replace, test.with, 1), cookie); a.Code != test.status {
			t.Fatal(a.Code)
		}
	}
	if a := s.send("POST", "/api/storage/resume", body, cookie); a.Code != 202 || n != 1 {
		t.Fatal(a.Code, n)
	}
}

func TestInspectInterruptedSetupRequiresOwner(t *testing.T) {
	n := 0
	s := newServerWith(t, Source{Storage: func(ctx context.Context, r storage.Request) (storage.Result, error) {
		if r.Op != "recheck" || r.Actor != 1 {
			t.Fatal("invalid request")
		}
		n++
		return storage.Result{Job: &storage.Receipt{ID: r.ID, Phase: "needs_review"}}, nil
	}}).withOwner()
	cookie := s.send("POST", "/api/signin", `{"name":"joão","password":"correct horse"}`).session(t)
	for _, test := range []struct {
		password string
		code     int
	}{{"", 403}, {"bad", 403}, {"correct horse", 200}} {
		a := s.send("POST", "/api/storage/recheck", `{"id":"AAAAAAAAAAAAAAAAAAAAAAAAAA","inspect":true,"password":"`+test.password+`"}`, cookie)
		if a.Code != test.code {
			t.Fatal(a.Code)
		}
	}
	if n != 1 {
		t.Fatal(n)
	}
}

package panel

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/tarikbc/KnurlOS/internal/unlock"
	"strings"
	"testing"
)

func unlockServer(t *testing.T, p *unlock.Plan) (*server, string, *int) {
	calls := 0
	s := newServerWith(t, Source{
		Unlock: func(context.Context) (unlock.Plan, error) { return *p, nil },
		Open: func(_ context.Context, rev string, key []byte, ro bool) (unlock.Progress, error) {
			calls++
			if string(key) != " a\nkey " || ro {
				t.Fatal("input changed")
			}
			op := unlock.Progress{ID: "op", Revision: rev, State: "opening"}
			p.Operation = &op
			return op, nil
		},
	}).withOwner()
	return s, s.send("POST", "/api/signin", `{"name":"joão","password":"correct horse"}`).session(t), &calls
}

const secretRequest = `{"secret":" a\nkey ","kind":"passphrase","revision":"first"}`

func TestOwnerUnlock(t *testing.T) {
	p := unlock.Plan{State: "closed", Revision: "first"}
	s, cookie, calls := unlockServer(t, &p)
	for _, method := range []string{"GET", "POST"} {
		s.send(method, "/api/unlock", secretRequest).want(t, 401, `{"error":"signin_needed"}`)
	}
	s.send("POST", "/api/unlock", secretRequest, cookie, "Sec-Fetch-Site: cross-site").want(t, 403, `{"error":"other_page"}`)
	s.send("POST", "/api/unlock", strings.Replace(secretRequest, "first", "old", 1), cookie).want(t, 409, `{"error":"stale"}`)
	s.send("POST", "/api/unlock", strings.Replace(secretRequest, "key", strings.Repeat("a", 1025), 1), cookie).want(t, 400, `{"error":"bad_request"}`)
	if *calls != 0 {
		t.Fatal(*calls)
	}
	if _, err := s.store.ResetOwner(t.Context(), s.code(), "new password"); err != nil {
		t.Fatal(err)
	}
	s.send("POST", "/api/unlock", secretRequest, cookie).want(t, 401, `{"error":"signin_needed"}`)
}
func TestLostResponse(t *testing.T) {
	p := unlock.Plan{State: "closed", Revision: "first"}
	s, cookie, calls := unlockServer(t, &p)
	for range 2 {
		a := s.send("POST", "/api/unlock", secretRequest, cookie)
		if a.Code != 202 || a.body["id"] != "op" {
			t.Fatal(a.Code, a.Body)
		}
	}
	if *calls != 1 {
		t.Fatal(*calls)
	}
}
func TestNoSecretEcho(t *testing.T) {
	p := unlock.Plan{State: "closed", Revision: "first", Recovery: "groups"}
	s, cookie, calls := unlockServer(t, &p)
	key := strings.Repeat("000000", 3) + "000001" + strings.Repeat("000000", 4)
	body, _ := json.Marshal(map[string]string{"secret": key, "revision": "first", "kind": "recovery"})
	s.send("POST", "/api/unlock", string(body), cookie).want(t, 400, `{"error":"invalid_group","group":4}`)
	if *calls != 0 {
		t.Fatal("bad group submitted")
	}
	for i := range 6 {
		p.Revision = fmt.Sprint(i)
		a := s.send("POST", "/api/unlock", strings.Replace(secretRequest, "first", p.Revision, 1), cookie)
		if strings.Contains(a.Body.String(), "key") || i < 5 && a.Code != 202 || i == 5 && a.Code != 429 {
			t.Fatal(i, a.Code, a.Body)
		}
		p.Operation.State, p.Operation.Problem = "failed", "wrong_secret"
	}
}

func TestResumeWithoutRepeatingKey(t *testing.T) {
	p := unlock.Plan{State: "resume", Revision: "this", Mounted: true}
	calls := 0
	s := newServerWith(t, Source{Unlock: func(context.Context) (unlock.Plan, error) { return p, nil }, Open: func(_ context.Context, rev string, key []byte, ro bool) (unlock.Progress, error) {
		if len(key) != 0 || ro {
			t.Fatal("key on retry")
		}
		calls++
		return unlock.Progress{ID: "new"}, nil
	}}).withOwner()
	cookie := s.send("POST", "/api/signin", `{"name":"joão","password":"correct horse"}`).session(t)
	const resume = `{"kind":"resume","revision":"this"}`
	if a := s.send("POST", "/api/unlock", resume, cookie); a.Code != 202 {
		t.Fatal(a.Code, a.Body)
	}
	p.State = "closed"
	p.Mounted = false
	s.send("POST", "/api/unlock", resume, cookie).want(t, 409, `{"error":"stale"}`)
	if calls != 1 {
		t.Fatal(calls)
	}
}

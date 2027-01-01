package panel

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/tarikbc/KnurlOS/internal/people"
)

type server struct {
	http.Handler
	t     *testing.T
	store *people.Store
	limit *people.Limiter
	file  string
}

func newServer(t *testing.T) *server {
	t.Helper()
	return newServerWith(t, Source{})
}

func newServerWith(t *testing.T, source Source) *server {
	t.Helper()
	file := filepath.Join(t.TempDir(), "panel.db")
	store, err := people.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	limit := people.NewLimiter()
	return &server{Handler(store, limit, source, fstest.MapFS{}), t, store, limit, file}
}

func (s *server) code() string {
	s.t.Helper()
	code, err := s.store.NewCode(s.t.Context())
	if err != nil {
		s.t.Fatal(err)
	}
	return code
}

// withOwner makes João with the password "correct horse".
func (s *server) withOwner() *server {
	s.t.Helper()
	if _, err := s.store.CreateOwner(s.t.Context(), s.code(), "João", "correct horse"); err != nil {
		s.t.Fatal(err)
	}
	return s
}

type answer struct {
	*httptest.ResponseRecorder
	body map[string]any
}

// send makes a request as the gate does it. A header is "Name: value".
func (s *server) send(method, path, body string, headers ...string) answer {
	s.t.Helper()
	r := httptest.NewRequest(method, "https://nas.local"+path, strings.NewReader(body))
	r.Header.Set("X-Forwarded-For", "192.0.2.1")
	for _, h := range headers {
		k, v, _ := strings.Cut(h, ": ")
		r.Header.Set(k, v)
	}
	a := answer{ResponseRecorder: httptest.NewRecorder()}
	s.ServeHTTP(a, r)
	if a.Body.Len() > 0 {
		if err := json.Unmarshal(a.Body.Bytes(), &a.body); err != nil {
			s.t.Fatalf("%s %s: %d, not JSON: %q", method, path, a.Code, a.Body)
		}
	}
	return a
}

func (a answer) want(t *testing.T, status int, body string) answer {
	t.Helper()
	var want map[string]any
	if body != "" {
		if err := json.Unmarshal([]byte(body), &want); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := json.Marshal(a.body)
	clean, _ := json.Marshal(want)
	if a.Code != status || !bytes.Equal(got, clean) {
		t.Fatalf("got %d %s, want %d %s", a.Code, got, status, clean)
	}
	if c := a.Header().Get("Cache-Control"); c != "no-store" {
		t.Fatalf("Cache-Control %q", c)
	}
	return a
}

// session gives the Cookie header of a signed-in answer.
func (a answer) session(t *testing.T) string {
	t.Helper()
	for _, c := range a.Result().Cookies() {
		if c.Name == "__Host-knurlos" && len(c.Value) == 43 {
			return "Cookie: " + c.Name + "=" + c.Value
		}
	}
	t.Fatalf("no session in %d %v", a.Code, a.Header())
	return ""
}

func (a answer) noSession(t *testing.T) {
	t.Helper()
	if c := a.Header().Get("Set-Cookie"); c != "" {
		t.Fatalf("got a cookie: %s", c)
	}
}

const signedIn = `{"setup":false,"person":{"name":"joão","role":"owner"}}`

func wrong(code string) string {
	if code[0] == 'A' {
		return "B" + code[1:]
	}
	return "A" + code[1:]
}

func TestState(t *testing.T) {
	t.Parallel()
	s := newServer(t)
	s.send("GET", "/api/state", "").want(t, 200, `{"setup":true}`)
	s.withOwner()
	s.send("GET", "/api/state", "").want(t, 200, `{"setup":false,"person":null}`)
	in := s.send("POST", "/api/signin", `{"name":"João","password":"correct horse"}`)
	s.send("GET", "/api/state", "", in.session(t)).want(t, 200, signedIn)
	s.send("GET", "/api/state", "", "Cookie: __Host-knurlos=nonsense").want(t, 200, `{"setup":false,"person":null}`)
}

func TestStateTellsStrangersNothing(t *testing.T) {
	t.Parallel()
	s := newServer(t).withOwner()
	if a := s.send("GET", "/api/state", ""); strings.Contains(strings.ToLower(a.Body.String()), "joão") {
		t.Fatalf("a stranger reads %s", a.Body)
	}
}

func TestSetupCheck(t *testing.T) {
	t.Parallel()
	s := newServer(t)
	code := s.code()
	s.send("POST", "/api/setup/check", `{"code":"`+code+`"}`).want(t, 204, "").noSession(t)
	for left := 9; left >= 0; left-- {
		a := s.send("POST", "/api/setup/check", `{"code":"`+wrong(code)+`"}`, "X-Forwarded-For: 192.0.2."+strconv.Itoa(10+left))
		if a.Code != 403 || a.body["error"] != "code_wrong" || a.body["left"] != float64(left) {
			t.Fatalf("got %d %v, want %d left", a.Code, a.body, left)
		}
	}
	s.send("POST", "/api/setup/check", `{"code":"`+code+`"}`).want(t, 410, `{"error":"code_dead"}`)
	s.withOwner()
	s.send("POST", "/api/setup/check", `{"code":"`+code+`"}`).want(t, 409, `{"error":"owner_exists"}`)
}

func TestSetup(t *testing.T) {
	t.Parallel()
	s := newServer(t)
	code := s.code()
	send := func(code, name, password string) answer {
		b, _ := json.Marshal(map[string]string{"code": code, "name": name, "password": password})
		return s.send("POST", "/api/setup", string(b))
	}
	send(code, " ", "correct horse").want(t, 400, `{"error":"name_missing"}`)
	send(code, strings.Repeat("a", 61), "correct horse").want(t, 400, `{"error":"name_long"}`)
	send(code, "João Silva", "correct horse").want(t, 400, `{"error":"username_space"}`)
	send(code, "João", "1234567").want(t, 400, `{"error":"password_short"}`)
	send(code, "João", strings.Repeat("a", 1025)).want(t, 400, `{"error":"password_long"}`)
	send(wrong(code), "João", "correct horse").want(t, 403, `{"error":"code_wrong","left":9}`).noSession(t)
	in := send(code, "João", "correct horse").want(t, 201, signedIn)
	s.send("GET", "/api/state", "", in.session(t)).want(t, 200, signedIn)
	send(code, "Maria", "correct horse").want(t, 409, `{"error":"owner_exists"}`).noSession(t)
}

func TestSetupWithADeadCode(t *testing.T) {
	t.Parallel()
	newServer(t).send("POST", "/api/setup", `{"code":"ABC-DEF","name":"João","password":"correct horse"}`).
		want(t, 410, `{"error":"code_dead"}`)
}

func TestSignIn(t *testing.T) {
	t.Parallel()
	s := newServer(t).withOwner()
	for _, b := range []string{`{"name":"João","password":"wrong horse"}`, `{"name":"Maria","password":"correct horse"}`, `{}`} {
		s.send("POST", "/api/signin", b).want(t, 403, `{"error":"signin_wrong"}`).noSession(t)
	}
	in := s.send("POST", "/api/signin", `{"name":" joão ","password":"correct horse"}`).want(t, 200, signedIn)
	s.send("GET", "/api/state", "", in.session(t)).want(t, 200, signedIn)
}

func TestSignInWaits(t *testing.T) {
	t.Parallel()
	s := newServer(t).withOwner()
	now := time.Now()
	s.limit.Now = func() time.Time { return now }
	const right = `{"name":"João","password":"correct horse"}`
	for range 5 {
		s.send("POST", "/api/signin", `{"name":"João","password":"wrong horse"}`).want(t, 403, `{"error":"signin_wrong"}`)
	}
	s.send("POST", "/api/signin", right).want(t, 429, `{"error":"wait","seconds":30}`).noSession(t)
	s.send("POST", "/api/signin", right, "X-Forwarded-For: 192.0.2.2").want(t, 200, signedIn)
	now = now.Add(29500 * time.Millisecond)
	s.send("POST", "/api/signin", right).want(t, 429, `{"error":"wait","seconds":1}`)
	now = now.Add(500 * time.Millisecond)
	s.send("POST", "/api/signin", right).want(t, 200, signedIn)
}

func TestReset(t *testing.T) {
	t.Parallel()
	s := newServer(t)
	s.send("POST", "/api/reset", `{"code":"ABC-DEF","password":"new password"}`).want(t, 409, `{"error":"no_owner"}`)
	s.withOwner()
	old := s.send("POST", "/api/signin", `{"name":"João","password":"correct horse"}`).session(t)
	s.send("POST", "/api/reset", `{"code":"ABC-DEF","password":"new password"}`).want(t, 410, `{"error":"code_dead"}`)
	code := s.code()
	s.send("POST", "/api/reset", `{"code":"`+code+`","password":"short"}`).want(t, 400, `{"error":"password_short"}`)
	s.send("POST", "/api/reset", `{"code":"`+code+`","password":"`+strings.Repeat("a", 1025)+`"}`).want(t, 400, `{"error":"password_long"}`)
	s.send("POST", "/api/reset", `{"code":"`+wrong(code)+`","password":"new password"}`).want(t, 403, `{"error":"code_wrong","left":9}`)
	in := s.send("POST", "/api/reset", `{"code":"`+code+`","password":"new password"}`).want(t, 200, signedIn)
	s.send("GET", "/api/state", "", in.session(t)).want(t, 200, signedIn)
	s.send("GET", "/api/state", "", old).want(t, 200, `{"setup":false,"person":null}`)
}

func TestSignOut(t *testing.T) {
	t.Parallel()
	s := newServer(t).withOwner()
	in := s.send("POST", "/api/signin", `{"name":"João","password":"correct horse"}`).session(t)
	out := s.send("POST", "/api/signout", "", in).want(t, 204, "")
	c := out.Result().Cookies()
	if len(c) != 1 || c[0].Name != "__Host-knurlos" || c[0].MaxAge >= 0 || !c[0].Secure || c[0].Path != "/" {
		t.Fatalf("the cookie stays: %v", out.Header())
	}
	s.send("GET", "/api/state", "", in).want(t, 200, `{"setup":false,"person":null}`)
	s.send("POST", "/api/signout", "").want(t, 204, "")
}

func TestUnknownAddress(t *testing.T) {
	t.Parallel()
	s := newServer(t).withOwner()
	in := s.send("POST", "/api/signin", `{"name":"João","password":"correct horse"}`).session(t)
	for _, try := range [][2]string{{"GET", "/api/disks"}, {"POST", "/api/state"}, {"GET", "/api/signin"}, {"GET", "/api/"}} {
		s.send(try[0], try[1], "").want(t, 401, `{"error":"signin_needed"}`)
		s.send(try[0], try[1], "", in).want(t, 404, `{"error":"not_found"}`)
	}
}

func TestCookieFlags(t *testing.T) {
	t.Parallel()
	s := newServer(t).withOwner()
	a := s.send("POST", "/api/signin", `{"name":"João","password":"correct horse"}`)
	a.session(t)
	c := a.Result().Cookies()[0]
	if !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Path != "/" || c.Domain != "" || c.MaxAge != 30*24*60*60 {
		t.Fatalf("%s", a.Header().Get("Set-Cookie"))
	}
}

// The session gets longer with each use, so the cookie must get longer too.
func TestCookieIsRenewed(t *testing.T) {
	t.Parallel()
	s := newServer(t).withOwner()
	in := s.send("POST", "/api/signin", `{"name":"João","password":"correct horse"}`).session(t)
	if again := s.send("GET", "/api/state", "", in).session(t); again != in {
		t.Fatal("another session")
	}
}

func TestOtherPageIsRefused(t *testing.T) {
	t.Parallel()
	s := newServer(t).withOwner()
	in := s.send("POST", "/api/signin", `{"name":"João","password":"correct horse"}`).session(t)
	for _, h := range []string{"Sec-Fetch-Site: cross-site", "Sec-Fetch-Site: same-site", "Origin: https://nas.local:8096"} {
		s.send("POST", "/api/signout", "", in, h).want(t, 403, `{"error":"other_page"}`)
		s.send("POST", "/api/signin", `{"name":"João","password":"correct horse"}`, h).want(t, 403, `{"error":"other_page"}`).noSession(t)
	}
	s.send("GET", "/api/state", "", in).want(t, 200, signedIn)
	s.send("POST", "/api/signout", "", in, "Sec-Fetch-Site: same-origin", "Origin: https://nas.local").want(t, 204, "")
}

func TestBadBody(t *testing.T) {
	t.Parallel()
	s := newServer(t).withOwner()
	big := `{"name":"João","password":"` + strings.Repeat("a", 17*1024) + `"}`
	s.send("POST", "/api/signin", big).want(t, 413, `{"error":"too_large"}`)
	for _, b := range []string{"", "nonsense", `{"name":1}`, `[]`, `{"name":"a"} x`} {
		s.send("POST", "/api/signin", b).want(t, 400, `{"error":"bad_request"}`)
	}
}

// Without the address of the visitor there is no limit, so there is no sign-in.
func TestNoVisitorAddress(t *testing.T) {
	t.Parallel()
	s := newServer(t).withOwner()
	s.send("POST", "/api/signin", `{"name":"João","password":"correct horse"}`, "X-Forwarded-For: ").want(t, 400, `{"error":"bad_request"}`)
}

// logged gives all that the panel writes into the log in this test.
func logged(t *testing.T) *bytes.Buffer {
	log, old := new(bytes.Buffer), slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(log, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })
	return log
}

func TestNothingSecretInTheLog(t *testing.T) {
	log := logged(t)

	s := newServer(t)
	code := s.code()
	in := s.send("POST", "/api/setup", `{"code":"`+code+`","name":"João","password":"correct horse"}`).session(t)
	s.send("POST", "/api/signin", `{"name":"João","password":"wrong horse"}`)
	s.send("GET", "/api/state", "", in)
	reset := s.code()
	s.send("POST", "/api/reset", `{"code":"`+wrong(reset)+`","password":"new password"}`)
	s.store.Close() // now each call is a fault of the server
	s.send("GET", "/api/state", "", in).want(t, 500, `{"error":"internal"}`)
	s.send("POST", "/api/signin", `{"name":"João","password":"correct horse"}`).want(t, 500, `{"error":"internal"}`)
	s.send("POST", "/api/reset", `{"code":"`+reset+`","password":"new password"}`).want(t, 500, `{"error":"internal"}`)

	if !strings.Contains(log.String(), "/api/signin") {
		t.Fatalf("the fault is not in the log: %q", log.String())
	}
	token := strings.TrimPrefix(in, "Cookie: __Host-knurlos=")
	for _, secret := range []string{code, reset, token, "correct horse", "wrong horse", "new password"} {
		if strings.Contains(log.String(), secret) {
			t.Errorf("%q is in the log", secret)
		}
	}
}

func TestScreensComeFromTheFiles(t *testing.T) {
	t.Parallel()
	s := newServer(t)
	h := Handler(s.store, s.limit, Source{}, fstest.MapFS{"index.html": {Data: []byte("<p>hello")}})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "https://nas.local/", nil))
	if b, _ := io.ReadAll(w.Body); w.Code != 200 || string(b) != "<p>hello" {
		t.Fatalf("%d %q", w.Code, b)
	}
}

// One device at home must not use up all tries of a code while the owner types it.
func TestOneAddressCannotKillACode(t *testing.T) {
	t.Parallel()
	for _, call := range []string{"/api/setup/check", "/api/setup", "/api/reset"} {
		s := newServer(t)
		if call == "/api/reset" {
			s.withOwner()
		}
		code := s.code()
		body := func(code string) string { return `{"code":"` + code + `","name":"João","password":"new password"}` }
		for range 5 {
			if a := s.send("POST", call, body(wrong(code))); a.Code != 403 {
				t.Fatalf("%s: %d %v", call, a.Code, a.body)
			}
		}
		for range 10 {
			// This is a real clock, and a busy computer needs some seconds for a code.
			a := s.send("POST", call, body(wrong(code)))
			if seconds, _ := a.body["seconds"].(float64); a.Code != 429 || a.body["error"] != "wait" || seconds < 1 || seconds > 30 {
				t.Fatalf("%s: %d %v", call, a.Code, a.body)
			}
		}
		if a := s.send("POST", call, body(code), "X-Forwarded-For: 192.0.2.2"); a.Code >= 300 {
			t.Fatalf("%s: the owner gets %d %v", call, a.Code, a.body)
		}
	}
}

// Only a wrong code is a wrong try. A short password or a double tap is not.
func TestOtherMistakesCostNoTry(t *testing.T) {
	t.Parallel()
	s := newServer(t)
	code := s.code()
	for range 7 {
		s.send("POST", "/api/setup/check", `{"code":"`+code+`"}`).want(t, 204, "")
		s.send("POST", "/api/setup", `{"code":"`+code+`","name":"João","password":"short"}`).want(t, 400, `{"error":"password_short"}`)
	}
	s.withOwner()
	for range 7 {
		s.send("POST", "/api/reset", `{"code":"ABC-DEF","password":"new password"}`).want(t, 410, `{"error":"code_dead"}`)
	}
}

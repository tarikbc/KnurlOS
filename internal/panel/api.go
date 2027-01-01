package panel

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"math"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/tarikbc/KnurlOS/internal/address"
	"github.com/tarikbc/KnurlOS/internal/people"
	"github.com/tarikbc/KnurlOS/web"
)

const (
	cookieName = "__Host-knurlos"
	cookieLife = 30 * 24 * time.Hour
	bodyMax    = 16 << 10
	deviceMax  = 200
)

type api struct {
	storagePlans approvals
	disks        attempts
	store        *people.Store
	limit        *people.Limiter // for passwords
	codes        *people.Limiter // for codes: one address must not use up all tries
	watch        *watch

	// mark is new after each start. With it the browser knows that the new address
	// leads to this server and not to another one.
	mark    string
	pending challenges
}

// Handler answers the requests that come from the gate. It trusts the address
// in X-Forwarded-For, because only the gate can reach it.
func Handler(s *people.Store, l *people.Limiter, source Source, files fs.FS) http.Handler {
	return handler(s, l, &watch{Source: source, store: s}, files)
}

func handler(s *people.Store, l *people.Limiter, server *watch, files fs.FS) http.Handler {
	a := &api{disks: attempts{limit: people.NewLimiter()}, store: s, limit: l, codes: people.NewLimiter(), watch: server, mark: rand.Text()}
	calls := http.NewServeMux()
	a.deviceRoutes(calls)
	a.storageRoutes(calls)
	a.deliveryRoutes(calls)
	a.signalRoutes(calls)
	calls.HandleFunc("GET /api/unlock", a.owner(a.diskState))
	calls.HandleFunc("POST /api/unlock", a.owner(a.openDisks))
	calls.HandleFunc("GET /api/state", a.state)
	calls.HandleFunc("POST /api/setup/check", a.setupCheck)
	calls.HandleFunc("POST /api/setup", a.setup)
	calls.HandleFunc("POST /api/signin", a.signIn)
	calls.HandleFunc("POST /api/reset", a.reset)
	calls.HandleFunc("POST /api/signout", a.signOut)
	calls.HandleFunc("GET /api/server", a.owner(a.server))
	calls.HandleFunc("GET /api/log", a.owner(a.log))
	calls.HandleFunc("POST /api/known/forget", a.owner(a.forget))
	calls.HandleFunc("GET /api/address", a.owner(a.address))
	calls.HandleFunc("POST /api/address", a.owner(a.setAddress))
	calls.HandleFunc("POST /api/address/again", a.owner(a.addressAgain))
	calls.HandleFunc("POST /api/address/stop", a.owner(a.stopAddress))
	calls.HandleFunc("GET /api/address/here", a.here)
	calls.HandleFunc("/", a.unknown)

	// Another page, also an app on another port of this server, must not change
	// something with the session of the person.
	own := http.NewCrossOriginProtection()
	own.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		send(w, http.StatusForbidden, failure{Error: "other_page"})
	}))

	all := http.NewServeMux()
	all.Handle("/api/", own.Handler(calls))
	all.Handle("/", web.Handler(files, a.mayAsk))
	return all
}

type failure struct {
	Error   string `json:"error"`
	Left    *int   `json:"left,omitempty"`
	Seconds int    `json:"seconds,omitempty"`
}

type person struct {
	Name string      `json:"name"`
	Role people.Role `json:"role"`
}

// send answers with JSON, or without a body if v is nil.
func send(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Cache-Control", "no-store")
	if v == nil {
		w.WriteHeader(status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

var failures = []struct {
	err    error
	status int
	name   string
}{
	{people.ErrUsernameSpace, http.StatusBadRequest, "username_space"},
	{people.ErrNameMissing, http.StatusBadRequest, "name_missing"},
	{people.ErrNameLong, http.StatusBadRequest, "name_long"},
	{people.ErrPasswordShort, http.StatusBadRequest, "password_short"},
	{people.ErrPasswordLong, http.StatusBadRequest, "password_long"},
	{people.ErrWrongSignIn, http.StatusForbidden, "signin_wrong"},
	{people.ErrNoSession, http.StatusForbidden, "signin_wrong"}, // the password changed at this moment
	{people.ErrCodeDead, http.StatusGone, "code_dead"},
	{people.ErrOwnerExists, http.StatusConflict, "owner_exists"},
	{people.ErrNoOwner, http.StatusConflict, "no_owner"},
	{people.ErrNotKnown, http.StatusNotFound, "not_found"},
	{errStillHere, http.StatusConflict, "still_here"},
	{errHelperDown, http.StatusServiceUnavailable, "helper_down"},
	{errGateDown, http.StatusServiceUnavailable, "gate_down"},
	{address.ErrDomain, http.StatusBadRequest, "domain_wrong"},
	{address.ErrToken, http.StatusBadRequest, "token_form"},
	{address.ErrReach, http.StatusConflict, "no_network"},
	{address.ErrNone, http.StatusConflict, "no_address"},
}

// fail answers with the name of a known error. All others are faults of the
// server and go to the log. No error text has a password, a code or a session.
func fail(w http.ResponseWriter, r *http.Request, err error) {
	if wrong, ok := errors.AsType[*people.CodeError](err); ok {
		send(w, http.StatusForbidden, failure{Error: "code_wrong", Left: &wrong.Left})
		return
	}
	for _, f := range failures {
		if errors.Is(err, f.err) {
			send(w, f.status, failure{Error: f.name})
			return
		}
	}
	if r.Context().Err() == nil {
		slog.Error("a request failed", "call", r.URL.Path, "error", err)
	}
	send(w, http.StatusInternalServerError, failure{Error: "internal"})
}

// read fills v from the body. If it cannot, it answers and gives false.
func read(w http.ResponseWriter, r *http.Request, v any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, bodyMax))
	err := d.Decode(v)
	if err == nil {
		if _, more := d.Token(); more != io.EOF {
			err = errors.Join(errors.New("text after the end"), more)
		}
	}
	if _, large := errors.AsType[*http.MaxBytesError](err); large {
		send(w, http.StatusRequestEntityTooLarge, failure{Error: "too_large"})
		return false
	} else if err != nil {
		send(w, http.StatusBadRequest, failure{Error: "bad_request"})
		return false
	}
	return true
}

func setCookie(w http.ResponseWriter, token string, life time.Duration) {
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: token, Path: "/", MaxAge: int(life / time.Second),
		Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode,
	})
}

// who finds the person of this request. The answer is nil for a stranger.
func (a *api) who(r *http.Request) (p *people.Person, token string, err error) {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return nil, "", nil
	}
	found, err := a.store.SessionPerson(r.Context(), c.Value)
	if errors.Is(err, people.ErrNoSession) {
		return nil, "", nil
	} else if err != nil {
		return nil, "", err
	}
	return &found, c.Value, nil
}

// enter signs the person in on this device and answers with the state.
func (a *api) enter(w http.ResponseWriter, r *http.Request, status int, p people.Person) {
	device := strings.ToValidUTF8(r.UserAgent(), "")
	token, err := a.store.NewSession(r.Context(), p, device[:min(len(device), deviceMax)])
	if err != nil {
		fail(w, r, err)
		return
	}
	setCookie(w, token, cookieLife)
	sendState(w, status, &p)
}

func sendState(w http.ResponseWriter, status int, p *people.Person) {
	var answer struct {
		Setup  bool    `json:"setup"`
		Person *person `json:"person"`
	}
	if p != nil {
		answer.Person = &person{p.Name, p.Role}
	}
	send(w, status, answer)
}

// take asks the limiter for one try. If there is none now, it answers and gives
// false. Call the function that comes back when the try was not a wrong one.
func take(w http.ResponseWriter, r *http.Request, l *people.Limiter) (giveBack func(), ok bool) {
	from, err := netip.ParseAddr(r.Header.Get("X-Forwarded-For"))
	if err != nil {
		send(w, http.StatusBadRequest, failure{Error: "bad_request"})
		return nil, false
	}
	if wait := l.Take(from); wait > 0 {
		send(w, http.StatusTooManyRequests, failure{Error: "wait", Seconds: int(math.Ceil(wait.Seconds()))})
		return nil, false
	}
	return func() { l.Right(from) }, true
}

// tryCode runs a call that needs a code. It answers if the call fails.
func (a *api) tryCode(w http.ResponseWriter, r *http.Request, call func() error) bool {
	giveBack, ok := take(w, r, a.codes)
	if !ok {
		return false
	}
	err := call()
	if _, wrong := errors.AsType[*people.CodeError](err); !wrong {
		giveBack()
	}
	if err != nil {
		fail(w, r, err)
	}
	return err == nil
}

func (a *api) state(w http.ResponseWriter, r *http.Request) {
	has, err := a.store.HasOwner(r.Context())
	if err != nil {
		fail(w, r, err)
		return
	}
	if !has {
		send(w, http.StatusOK, map[string]bool{"setup": true})
		return
	}
	p, token, err := a.who(r)
	if err != nil {
		fail(w, r, err)
		return
	}
	if p != nil {
		setCookie(w, token, cookieLife) // each use makes the session longer
	}
	sendState(w, http.StatusOK, p)
}

func (a *api) setupCheck(w http.ResponseWriter, r *http.Request) {
	var in struct{ Code string }
	if !read(w, r, &in) {
		return
	}
	if a.tryCode(w, r, func() error { return a.store.CheckCode(r.Context(), in.Code) }) {
		send(w, http.StatusNoContent, nil)
	}
}

func (a *api) setup(w http.ResponseWriter, r *http.Request) {
	var in struct{ Code, Name, Password string }
	if !read(w, r, &in) {
		return
	}
	var p people.Person
	if a.tryCode(w, r, func() (err error) {
		p, err = a.store.CreateOwner(r.Context(), in.Code, in.Name, in.Password)
		return err
	}) {
		a.enter(w, r, http.StatusCreated, p)
	}
}

func (a *api) signIn(w http.ResponseWriter, r *http.Request) {
	var in struct{ Name, Password string }
	if !read(w, r, &in) {
		return
	}
	giveBack, ok := take(w, r, a.limit)
	if !ok {
		return
	}
	p, err := a.store.SignIn(r.Context(), in.Name, in.Password)
	if err != nil {
		fail(w, r, err)
		return
	}
	giveBack()
	a.enter(w, r, http.StatusOK, p)
}

func (a *api) reset(w http.ResponseWriter, r *http.Request) {
	var in struct{ Code, Password string }
	if !read(w, r, &in) {
		return
	}
	var p people.Person
	if a.tryCode(w, r, func() (err error) {
		p, err = a.store.ResetOwner(r.Context(), in.Code, in.Password)
		return err
	}) {
		a.enter(w, r, http.StatusOK, p)
	}
}

func (a *api) signOut(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(cookieName); err == nil {
		if err := a.store.EndSession(r.Context(), c.Value); err != nil {
			fail(w, r, err)
			return
		}
	}
	setCookie(w, "", -time.Second)
	send(w, http.StatusNoContent, nil)
}

func (a *api) unknown(w http.ResponseWriter, r *http.Request) {
	p, _, err := a.who(r)
	switch {
	case err != nil:
		fail(w, r, err)
	case p == nil:
		send(w, http.StatusUnauthorized, failure{Error: "signin_needed"})
	default:
		send(w, http.StatusNotFound, failure{Error: "not_found"})
	}
}

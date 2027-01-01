package panel

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/tarikbc/KnurlOS/internal/address"
	"github.com/tarikbc/KnurlOS/internal/people"
)

// Address is the safe address of the server. The gate has it.
type Address interface {
	Status(ctx context.Context) (address.Status, error)
	Set(ctx context.Context, s address.Setting) error
	Again(ctx context.Context, take string) error
	Stop(ctx context.Context) (left []string, err error)
}

const addressTime = 2 * time.Second // the page waits for this

var errGateDown = errors.New("the gate does not answer")

func (w *watch) addressNow(ctx context.Context) (s address.Status, err error) {
	if w.Address == nil {
		return s, nil
	}
	ctx, cancel := context.WithTimeout(ctx, addressTime)
	defer cancel()
	s, err = w.Address.Status(ctx)
	if err != nil && ctx.Err() == nil && !w.shut.Swap(true) { // one line in the log, as for the helper
		slog.Error("the gate does not say how the safe address is", "error", err)
	}
	if err != nil {
		return s, errGateDown
	}
	w.shut.Store(false)
	return s, nil
}

func (a *api) address(w http.ResponseWriter, r *http.Request) {
	s, err := a.watch.addressNow(r.Context())
	if err != nil {
		fail(w, r, err)
		return
	}
	send(w, http.StatusOK, struct {
		address.Status
		Here string `json:"here"`
	}{s, a.mark})
}

// here answers any page, because the browser has no session for the new address.
func (a *api) here(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	send(w, http.StatusOK, map[string]string{"here": a.mark})
}

// addressFailed answers with a mistake of the owner, or says that the gate is down.
func addressFailed(w http.ResponseWriter, r *http.Request, err error) {
	for _, known := range []error{address.ErrDomain, address.ErrToken, address.ErrReach, address.ErrNone} {
		if errors.Is(err, known) {
			fail(w, r, known)
			return
		}
	}
	slog.Error("the safe address", "call", r.URL.Path, "error", err)
	fail(w, r, errGateDown)
}

// setAddress needs the password again: who has the address, has the way in.
func (a *api) setAddress(w http.ResponseWriter, r *http.Request) {
	var in struct {
		address.Setting
		Password string
	}
	if !read(w, r, &in) {
		return
	}
	if !a.samePerson(w, r, in.Password) {
		return
	}
	if err := a.watch.Address.Set(r.Context(), in.Setting); err != nil {
		addressFailed(w, r, err)
		return
	}
	if a.watch.Alerts != nil {
		a.watch.Alerts.Refresh()
	}
	send(w, http.StatusNoContent, nil)
}

// samePerson checks the password of the person who is signed in. If it is wrong,
// it answers and gives false.
func (a *api) samePerson(w http.ResponseWriter, r *http.Request, password string) bool {
	p, _, err := a.who(r)
	if err == nil && p == nil {
		err = people.ErrNoSession
	}
	if err != nil {
		fail(w, r, err)
		return false
	}
	giveBack, ok := take(w, r, a.limit)
	if !ok {
		return false
	}
	if _, err := a.store.SignIn(r.Context(), p.Name, password); err != nil {
		fail(w, r, err)
		return false
	}
	giveBack()
	return true
}

// A retry needs no new password. Replacing existing records does.
func (a *api) addressAgain(w http.ResponseWriter, r *http.Request) {
	var in struct{ Take, Password string }
	if !read(w, r, &in) {
		return
	}
	if in.Take != "" && !a.samePerson(w, r, in.Password) {
		return
	}
	if err := a.watch.Address.Again(r.Context(), in.Take); err != nil {
		addressFailed(w, r, err)
		return
	}
	if a.watch.Alerts != nil {
		a.watch.Alerts.Refresh()
	}
	send(w, http.StatusNoContent, nil)
}

// stopAddress needs the password: it deletes the name and the token.
func (a *api) stopAddress(w http.ResponseWriter, r *http.Request) {
	var in struct{ Password string }
	if !read(w, r, &in) || !a.samePerson(w, r, in.Password) {
		return
	}
	left, err := a.watch.Address.Stop(r.Context())
	if err != nil {
		addressFailed(w, r, err)
		return
	}
	if a.watch.Alerts != nil {
		a.watch.Alerts.Refresh()
	}
	send(w, http.StatusOK, map[string][]string{"left": append([]string{}, left...)})
}

// mayAsk gives the addresses that the page of the owner may ask besides its own:
// the safe address with its second name, so that the browser can test them.
func (a *api) mayAsk(r *http.Request) []string {
	p, _, err := a.who(r)
	if err != nil || p == nil || p.Role != people.Owner {
		return nil
	}
	s, err := a.watch.addressNow(r.Context())
	if err != nil || s.Domain == "" {
		return nil
	}
	end := ""
	if _, port, err := net.SplitHostPort(r.Host); err == nil {
		if n, err := strconv.ParseUint(port, 10, 16); err == nil && n != 443 {
			end = ":" + strconv.FormatUint(n, 10)
		}
	}
	return []string{"https://" + s.Domain + end, "https://home." + s.Domain + end}
}

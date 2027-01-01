package panel

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/tarikbc/KnurlOS/internal/address"
	"github.com/tarikbc/KnurlOS/internal/helper"
	"github.com/tarikbc/KnurlOS/internal/judge"
	"github.com/tarikbc/KnurlOS/internal/look"
	"github.com/tarikbc/KnurlOS/internal/people"
	"github.com/tarikbc/KnurlOS/internal/storage"
	"github.com/tarikbc/KnurlOS/internal/unlock"
	"github.com/tarikbc/KnurlOS/words"
)

// Source is where the facts about the server come from.
type Source struct {
	Storage func(context.Context, storage.Request) (storage.Result, error)
	Events  func(context.Context, string) (look.Facts, error)
	Unlock  func(context.Context) (unlock.Plan, error)
	Open    func(context.Context, string, []byte, bool) (unlock.Progress, error)
	Look    func(ctx context.Context) (look.Facts, error)
	Log     func(ctx context.Context, kind, id string) ([]string, error)
	Address Address
}

// Sockets is the source of the real panel: the helper, which has more rights, and
// the gate, which has the network.
func Sockets(helperPath, gatePath string) Source {
	return Source{
		Storage: func(ctx context.Context, in storage.Request) (storage.Result, error) {
			return helper.AskStorage(ctx, helperPath, in)
		},
		Events: func(ctx context.Context, kind string) (look.Facts, error) {
			return helper.AskEvents(ctx, helperPath, kind)
		},
		Unlock: func(ctx context.Context) (unlock.Plan, error) { return helper.AskUnlock(ctx, helperPath) },
		Open: func(ctx context.Context, rev string, key []byte, ro bool) (unlock.Progress, error) {
			return helper.AskOpen(ctx, helperPath, rev, key, ro)
		},
		Look: func(ctx context.Context) (look.Facts, error) { return helper.Ask(ctx, helperPath) },
		Log: func(ctx context.Context, kind, id string) ([]string, error) {
			return helper.AskLog(ctx, helperPath, kind, id)
		},
		Address: address.At(gatePath),
	}
}

var errHelperDown = errors.New("the helper does not answer")

// watch says how the server is.
type watch struct {
	Alerts *Observer
	Source
	store *people.Store
	down  atomic.Bool
	shut  atomic.Bool // the gate does not answer
}

// serverView is the answer of GET /api/server. The page takes each time from Now,
// so its own clock can be wrong.
type serverView struct {
	Now      time.Time       `json:"now"`
	Unlock   *unlock.Plan    `json:"unlock,omitempty"`
	Findings []judge.Finding `json:"findings"`
	Facts    look.Facts      `json:"facts"`
	Address  *address.Status `json:"address"` // null if the gate does not answer
}

func (w *watch) look(ctx context.Context) (look.Facts, error) {
	f, err := w.Look(ctx)
	if err != nil && ctx.Err() == nil && !w.down.Swap(true) { // one line in the log, not one for each question
		slog.Error("the helper does not answer", "error", err)
	}
	if err != nil {
		return f, errHelperDown
	}
	w.down.Store(false)
	return f, nil
}

func (w *watch) view(ctx context.Context) (v serverView, err error) {
	// Neither reader needs the other. A stalled disk must not add the
	// gate's timeout to the time the owner waits.
	type reply struct {
		status address.Status
		err    error
	}
	gate := make(chan reply, 1)
	disks := make(chan unlock.Plan, 1)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { s, err := w.addressNow(ctx); gate <- reply{s, err} }()
	go func() { disks <- w.diskPlan(ctx) }()
	f, err := w.look(ctx)
	if err != nil {
		return v, err
	}
	known, err := w.store.Known(ctx)
	if err != nil {
		return v, err
	}
	// The disks and the storages that should be here, with the new ones.
	known, err = w.store.Keep(ctx, judge.Seen(f, known), judge.Replaced(f, known))
	if err != nil {
		return v, err
	}
	judge.Recall(&f, known)
	name(&f, known)
	v.Now, f.Now = f.Now, time.Time{}
	v.Findings, v.Facts = judge.Judge(f, known, v.Now), f
	result := <-gate
	a := result.status
	if result.err != nil {
		v.Findings = judge.Join(v.Findings, judge.Unseen("address"))
	} else {
		v.Findings, v.Address = judge.Join(v.Findings, judge.Address(a, v.Now)), &a
	}
	p := <-disks
	if p.State != "off" {
		v.Unlock = &p
	}
	if w.Alerts != nil {
		w.Alerts.Live(v.Findings, v.Facts, v.Unlock, v.Now)
	}
	return v, nil
}

// name gives each disk the name that the owner sees.
func name(f *look.Facts, known []judge.Known) {
	names := map[string]string{}
	for i, k := range known {
		if k.Kind != "disk" {
			continue
		}
		known[i].Name = words.T("disk.name", "n", strconv.Itoa(k.Number))
		if k.Number == 0 {
			known[i].Name = words.T("disks.system")
		}
		names[k.ID] = known[i].Name
	}
	for i, d := range f.Disks.Values {
		name := names[d.ID]
		switch {
		case name != "":
		case d.Early:
			name = words.T("disk.new")
		case d.Kind == "sd":
			name = words.T("disk.card")
		default:
			name = words.T("disk.usb")
		}
		f.Disks.Values[i].Name = name
	}
	for i, s := range f.Storages.Values {
		if s.Name == "" {
			f.Storages.Values[i].Name = words.T("disks.system")
		}
	}
}

// forget ends the search for a disk or a storage that is gone for good.
func (w *watch) forget(ctx context.Context, id string) error {
	f, err := w.look(ctx)
	if err != nil {
		return err
	}
	if f.Disks.Problem != "" || f.Storages.Problem != "" {
		return errHelperDown
	}
	if slices.ContainsFunc(f.Disks.Values, func(d look.Disk) bool { return d.ID == id }) ||
		slices.ContainsFunc(f.Storages.Values, func(s look.Storage) bool { return s.ID == id }) {
		return errStillHere
	}
	return w.store.Forget(ctx, id)
}

var errStillHere = errors.New("it is still here")

// owner lets only the owner in.
func (a *api) owner(call http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, _, err := a.who(r)
		switch {
		case err != nil:
			fail(w, r, err)
		case p == nil:
			send(w, http.StatusUnauthorized, failure{Error: "signin_needed"})
		case p.Role != people.Owner:
			send(w, http.StatusForbidden, failure{Error: "not_owner"})
		default:
			call(w, r)
		}
	}
}

func (a *api) server(w http.ResponseWriter, r *http.Request) {
	v, err := a.watch.view(r.Context())
	if err != nil {
		fail(w, r, err)
		return
	}
	send(w, http.StatusOK, v)
}

// log gives the last lines of an app or a job. They can have secrets, so they go
// to the owner and to no other place.
func (a *api) log(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	kind, id := "app", q.Get("app")
	if id == "" {
		kind, id = "job", q.Get("job")
	}
	if id == "" || q.Has("app") && q.Has("job") {
		send(w, http.StatusBadRequest, failure{Error: "bad_request"})
		return
	}
	lines, err := a.watch.Log(r.Context(), kind, id)
	switch {
	case errors.Is(err, helper.ErrUnknown):
		send(w, http.StatusNotFound, failure{Error: "not_found"})
	case err != nil:
		slog.Error("the last lines cannot be read", "of", id, "error", err)
		fail(w, r, errHelperDown)
	default:
		send(w, http.StatusOK, map[string][]string{"lines": append([]string{}, lines...)})
	}
}

func (a *api) forget(w http.ResponseWriter, r *http.Request) {
	var in struct{ ID string }
	if !read(w, r, &in) {
		return
	}
	if err := a.watch.forget(r.Context(), in.ID); err != nil {
		fail(w, r, err)
		return
	}
	send(w, http.StatusNoContent, nil)
}

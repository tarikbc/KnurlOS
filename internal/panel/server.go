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

	"github.com/tarikbc/KnurlOS/internal/helper"
	"github.com/tarikbc/KnurlOS/internal/judge"
	"github.com/tarikbc/KnurlOS/internal/look"
	"github.com/tarikbc/KnurlOS/internal/people"
	"github.com/tarikbc/KnurlOS/words"
)

// Source is where the facts about the server come from.
type Source struct {
	Look func(ctx context.Context) (look.Facts, error)
	Log  func(ctx context.Context, kind, id string) ([]string, error)
}

// Socket is the source of the real panel: the helper, which has more rights.
func Socket(path string) Source {
	return Source{
		Look: func(ctx context.Context) (look.Facts, error) { return helper.Ask(ctx, path) },
		Log: func(ctx context.Context, kind, id string) ([]string, error) {
			return helper.AskLog(ctx, path, kind, id)
		},
	}
}

var errHelperDown = errors.New("the helper does not answer")

// watch says how the server is.
type watch struct {
	Source
	store *people.Store
	down  atomic.Bool
}

// serverView is the answer of GET /api/server. The page takes each time from Now,
// so its own clock can be wrong.
type serverView struct {
	Now      time.Time       `json:"now"`
	Findings []judge.Finding `json:"findings"`
	Facts    look.Facts      `json:"facts"`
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
	f, err := w.look(ctx)
	if err != nil {
		return v, err
	}
	known, err := w.known(ctx, f)
	if err != nil {
		return v, err
	}
	name(&f, known)
	v.Now, f.Now = f.Now, time.Time{}
	v.Findings, v.Facts = judge.Judge(f, known, v.Now), f
	return v, nil
}

// known gives the disks and the storages that should be here, and keeps the new
// ones.
func (w *watch) known(ctx context.Context, f look.Facts) ([]judge.Known, error) {
	known, err := w.store.Known(ctx)
	if err != nil {
		return nil, err
	}
	for _, id := range judge.Replaced(f, known) {
		if err := w.store.Forget(ctx, id); err != nil && !errors.Is(err, people.ErrNotKnown) {
			return nil, err
		}
	}
	return w.store.Keep(ctx, judge.Seen(f, known))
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
		f.Disks.Values[i].Name = names[d.ID]
		if names[d.ID] == "" {
			f.Disks.Values[i].Name = words.T("disk.usb")
		}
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

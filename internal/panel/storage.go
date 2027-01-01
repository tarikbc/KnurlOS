package panel

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"github.com/tarikbc/KnurlOS/internal/passkey"
	"github.com/tarikbc/KnurlOS/internal/people"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/tarikbc/KnurlOS/internal/storage"
)

const reviewLife = 15 * time.Minute

type approval struct {
	delivered     chan struct{}
	plan          storage.Plan
	session       [32]byte
	key           []byte
	index         int
	checked, sent bool
	auth          [32]byte
	until         time.Time
	job           *storage.Receipt
}

func (p *approval) erase() { clear(p.key); p.key = nil }

type approvals struct {
	sync.Mutex
	list map[string]*approval
}

func (b *approvals) forget(id string) {
	if p := b.list[id]; p != nil {
		p.erase()
		delete(b.list, id)
	}
}
func (a *api) storageRoutes(m *http.ServeMux) {
	a.storagePlans.list = map[string]*approval{}
	for _, post := range []string{"preview", "plan", "passkey", "paper", "paper/check", "authorize", "resume", "recheck", "confirm", "cancel", "reveal", "testpaper"} {
		m.HandleFunc("POST /api/storage/"+post, a.owner(a.storageCall))
	}
	m.HandleFunc("GET /api/storage", a.owner(a.storageCall))
	m.HandleFunc("GET /api/storage/jobs/{id}", a.owner(a.storageCall))
}
func requiresSlide(action string) bool {
	switch action {
	case "create", "add", "replace", "convert", "rebuild", "migrate", "passphrase", "recovery":
		return true
	}
	return false
}
func paperNeeded(action string) bool {
	return action == "create" || action == "recovery" || action == "migrate"
}
func (a *api) storageCall(w http.ResponseWriter, r *http.Request) {
	p, session, err := a.who(r)
	if err != nil || p == nil {
		fail(w, r, errHelperDown)
		return
	}
	bad := func(code int, s string) { send(w, code, failure{Error: s}) }
	if a.watch.Storage == nil {
		bad(503, "helper_down")
		return
	}
	ctx := r.Context()
	invoke := func(in storage.Request) (storage.Result, bool) {
		defer in.Clear()
		failedSecret := false
		if in.Op == "preview" && len(in.Secret) > 0 || in.Op == "testpaper" || in.Op == "reveal" {
			refund, ok := take(w, r, a.disks.limit)
			if !ok {
				return storage.Result{}, false
			}
			defer func() {
				if !failedSecret {
					refund()
				}
			}()
		}
		in.Actor = p.ID
		in.OwnerName = p.Name
		v, err := a.watch.Storage(ctx, in)
		if err != nil {
			bad(503, "helper_down")
			return v, false
		}
		if v.Error != "" {
			failedSecret = v.Error == "wrong_secret" || v.Error == "invalid_group"
			code := 409
			switch v.Error {
			case "bad_request", "invalid_group":
				code = 400
			case "not_found":
				code = 404
			case "helper_down", "journal":
				code = 503
			case "wrong_secret":
				code = 403
			}
			bad(code, v.Error)
			return v, false
		}
		return v, true
	}
	if r.Method == http.MethodGet {
		if id := r.PathValue("id"); id != "" {
			v, ok := invoke(storage.Request{Op: "job", ID: id})
			if !ok {
				return
			}
			if v.Job == nil {
				bad(404, "not_found")
				return
			}
			send(w, 200, v.Job)
			return
		}
		v, ok := invoke(storage.Request{Op: "scan"})
		if !ok {
			return
		}
		send(w, 200, struct {
			storage.Inventory
			Job     *storage.Receipt `json:"job,omitempty"`
			Summary *storage.Summary `json:"summary,omitempty"`
		}{v.Inventory, v.Job, v.Summary})
		return
	}
	var in struct {
		storage.Intent
		Inspect                                  bool
		ID, Password, Token, Group, Secret, Next string
		Assertion                                *storageAssertion
		Index                                    int
		Slide                                    bool
	}
	if !read(w, r, &in) {
		return
	}
	if len(in.Secret) > 1024 || len(in.Next) > 1024 || len(in.Group) > 6 || len(in.Units) > 0 || len(in.IDs) > 64 || len(in.Folders) > 256 {
		bad(400, "bad_request")
		return
	}
	sess := sha256.Sum256([]byte(session))
	b := &a.storagePlans
	op := strings.TrimPrefix(r.URL.Path, "/api/storage/")
	now := a.store.Now()
	switch op {
	case "resume":
		if in.ID == "" || !in.Slide || in.Revision == "" || in.Secret == "" || len(in.Next) < 12 {
			bad(400, "bad_request")
			return
		}
		if !a.samePerson(w, r, in.Password) {
			return
		}
		current, token, e := a.who(r)
		if e != nil || token != session || current == nil || current.Role != p.Role || current.ID != p.ID {
			bad(401, "signin_needed")
			return
		}
		v, ok := invoke(storage.Request{Op: "resume", ID: in.ID, Intent: storage.Intent{Revision: in.Revision}, Secret: []byte(in.Secret), Next: []byte(in.Next), Slide: in.Slide})
		if ok {
			if v.Job == nil {
				bad(503, "helper_down")
				return
			}
			send(w, 202, v.Job)
		}
		return
	case "recheck":
		if in.Inspect && !a.samePerson(w, r, in.Password) {
			return
		}
		v, ok := invoke(storage.Request{Op: "recheck", ID: in.ID, Inspect: in.Inspect})
		if ok {
			send(w, 200, v.Job)
		}
		return
	case "preview":
		in.Intent.Action = "preview"
		v, ok := invoke(storage.Request{Op: "preview", Intent: in.Intent, Secret: []byte(in.Secret)})
		if !ok {
			return
		}
		if v.Preview == nil {
			bad(503, "helper_down")
			return
		}
		send(w, 200, v.Preview)
		return
	case "reveal", "testpaper":
		if in.Secret == "" {
			bad(400, "bad_request")
			return
		}
		if !a.samePerson(w, r, in.Password) {
			return
		}
		if op == "testpaper" && (in.Index < 1 || in.Index > 8 || !storage.ValidGroup(in.Group)) {
			bad(400, "invalid_group")
			return
		}
		v, ok := invoke(storage.Request{Op: op, Secret: []byte(in.Secret), Index: in.Index, Paper: []byte(in.Group)})
		if !ok {
			return
		}
		if op == "reveal" {
			send(w, 200, map[string]any{"groups": v.Groups})
		} else {
			send(w, 204, nil)
		}
		return
	case "plan":
		if in.Action == "" || in.Revision == "" || in.Secret != "" || in.Next != "" {
			bad(400, "bad_request")
			return
		}
		v, ok := invoke(storage.Request{Op: "plan", Intent: in.Intent})
		if !ok {
			return
		}
		if v.Plan == nil || v.Plan.ID == "" || !v.Plan.Expires.After(now) {
			bad(409, "stale")
			return
		}
		v.Plan.Actor = p.ID
		b.Lock()
		for k, h := range b.list {
			if !h.plan.Expires.After(now) {
				b.forget(k)
			}
		}
		if len(b.list) >= 16 {
			b.Unlock()
			bad(429, "wait")
			return
		}
		id := v.Plan.ID
		holder := &approval{plan: *v.Plan, session: sess}
		b.list[id] = holder
		time.AfterFunc(reviewLife, func() {
			b.Lock()
			defer b.Unlock()
			if b.list[id] == holder {
				b.forget(id)
			}
		})
		b.Unlock()
		send(w, 200, v.Plan)
		return
	}
	// Password verification can be slow. Do not hold a global lock while
	// checking it. A later request must still have the same session and plan.
	if op == "passkey" || op == "authorize" {
		b.Lock()
		pending := b.list[in.ID]
		valid := pending != nil && !pending.sent && pending.session == sess && pending.plan.Actor == p.ID && now.Before(pending.plan.Expires)
		b.Unlock()
		if !valid {
			bad(409, "stale")
			return
		}
		if op == "passkey" || in.Assertion != nil {
			o := a.origin(r)
			if o.domain == "" {
				bad(403, "signin_wrong")
				return
			}
			o.session = "storage/" + session + "/" + in.ID
			if op == "passkey" {
				challenge := a.pending.issue(o, now)
				if challenge == nil {
					bad(429, "wait")
					return
				}
				send(w, 200, map[string]any{"domain": o.domain, "challenge": challenge})
				return
			}
			if !a.storagePasskey(w, r, *p, o, *in.Assertion) {
				return
			}
		} else if in.Password != "" {
			if !a.samePerson(w, r, in.Password) {
				return
			}
		} else if !a.store.FreshSession(ctx, session, reviewLife) {
			bad(403, "owner_required")
			return
		}
	}
	b.Lock()
	h := b.list[in.ID]
	if h == nil || h.session != sess || h.plan.Actor != p.ID || !h.plan.Expires.After(now) || now.Before(h.plan.Expires.Add(-reviewLife-time.Second)) {
		b.Unlock()
		bad(409, "stale")
		return
	}
	if h.sent {
		delivered := h.delivered
		same := op == "confirm" && h.auth == sha256.Sum256([]byte(in.Token))
		b.Unlock()
		if !same {
			bad(409, "stale")
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-delivered:
		}
		b.Lock()
		job := h.job
		b.Unlock()
		if job != nil {
			send(w, 202, job)
			return
		}
		v, ok := invoke(storage.Request{Op: "job", ID: in.ID})
		if !ok {
			return
		}
		if v.Job == nil {
			bad(409, "busy")
			return
		}
		send(w, 202, v.Job)
		return
	}
	action := h.plan.Intent.Action
	switch op {
	case "cancel":
		b.forget(in.ID)
		b.Unlock()
		send(w, 204, nil)
	case "paper":
		if !paperNeeded(action) || h.key != nil {
			b.Unlock()
			bad(409, "stale")
			return
		}
		groups, err := storage.NewPaper()
		idx, e := rand.Int(rand.Reader, big.NewInt(8))
		if err != nil || e != nil {
			b.Unlock()
			bad(503, "helper_down")
			return
		}
		h.key = []byte(strings.Join(groups[:], ""))
		h.index = int(idx.Int64()) + 1
		index := h.index
		b.Unlock()
		send(w, 200, map[string]any{"groups": groups, "index": index})
	case "paper/check":
		if len(h.key) != 48 || h.index < 1 {
			b.Unlock()
			bad(409, "stale")
			return
		}
		off := (h.index - 1) * 6
		refund, ok := take(w, r, a.disks.limit)
		if !ok {
			b.Unlock()
			return
		}
		if subtle.ConstantTimeCompare(h.key[off:off+6], []byte(in.Group)) != 1 {
			b.Unlock()
			bad(400, "invalid_group")
			return
		}
		refund()
		h.checked = true
		b.Unlock()
		send(w, 200, map[string]bool{"checked": true})
	case "authorize":
		if paperNeeded(action) && !h.checked {
			b.Unlock()
			bad(409, "paper_required")
			return
		}
		token := rand.Text()
		h.auth = sha256.Sum256([]byte(token))
		h.until = now.Add(2 * time.Minute)
		b.Unlock()
		send(w, 200, map[string]string{"token": token})
	case "confirm":
		if requiresSlide(action) && !in.Slide {
			b.Unlock()
			bad(400, "bad_request")
			return
		}
		if !now.Before(h.until) || in.Token == "" || h.auth != sha256.Sum256([]byte(in.Token)) || paperNeeded(action) && !h.checked {
			b.Unlock()
			bad(409, "stale")
			return
		}
		who, s, e := a.who(r)
		if e != nil || who == nil || s != session || who.ID != p.ID || who.Role != p.Role {
			b.forget(in.ID)
			b.Unlock()
			bad(401, "signin_needed")
			return
		}
		req := storage.Request{Op: "confirm", ID: in.ID, Expires: h.plan.Expires, Intent: h.plan.Intent, Slide: in.Slide, Secret: []byte(in.Secret), Next: []byte(in.Next), Paper: h.key}
		h.key = nil
		h.sent = true
		h.delivered = make(chan struct{})
		defer close(h.delivered)
		b.Unlock()
		v, ok := invoke(req)
		if !ok {
			return
		}
		if v.Job == nil {
			bad(503, "helper_down")
			return
		}
		b.Lock()
		h.job = v.Job
		b.Unlock()
		send(w, 202, v.Job)
	default:
		b.Unlock()
		bad(400, "bad_request")
	}
}

type storageAssertion struct {
	passkey.Assertion
	Challenge, User []byte
}

func (a *api) storagePasskey(w http.ResponseWriter, r *http.Request, owner people.Person, o ceremony, in storageAssertion) bool {
	giveBack, ok := take(w, r, a.limit)
	if !ok {
		return false
	}
	if !a.pending.accept(in.Challenge, o, a.store.Now()) {
		fail(w, r, people.ErrWrongSignIn)
		return false
	}
	key, p, err := a.store.Passkey(r.Context(), o.domain, in.ID)
	if err != nil || p.ID != owner.ID || !bytes.Equal(in.User, handle(p, o.domain)) {
		fail(w, r, people.ErrWrongSignIn)
		return false
	}
	count, err := passkey.Check(in.Assertion, key, passkey.Want{Challenge: in.Challenge, Origin: o.origin, Domain: o.domain})
	if err != nil || a.store.UsedPasskey(r.Context(), p, key, count) != nil {
		fail(w, r, people.ErrWrongSignIn)
		return false
	}
	giveBack()
	return true
}

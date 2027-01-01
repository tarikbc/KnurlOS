package panel

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/tarikbc/KnurlOS/internal/people"
	"github.com/tarikbc/KnurlOS/internal/unlock"
)

type attempts struct {
	mu        sync.Mutex
	limit     *people.Limiter
	operation string
	refund    func()
}

func (w *watch) diskPlan(ctx context.Context) unlock.Plan {
	if w.Unlock == nil {
		return unlock.Plan{State: "off"}
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	p, err := w.Unlock(ctx)
	if err != nil {
		return unlock.Plan{State: "unknown"}
	}
	return p
}

func (a *api) diskState(w http.ResponseWriter, r *http.Request) {
	send(w, 200, a.watch.diskPlan(r.Context()))
}

// Grouped recovery keys have one decimal Luhn check digit per group.
// Existing LUKS text keys and passphrases never pass through this conversion.
func checkedGroups(text string) (string, int) {
	digits := strings.NewReplacer(" ", "", "-", "").Replace(text)
	for i := range 8 {
		total := 0
		for j := range 6 {
			k := 6*i + j
			if k >= len(digits) || digits[k] < '0' || digits[k] > '9' {
				return "", i + 1
			}
			n := int(digits[k] - '0')
			if j%2 == 0 {
				n *= 2
				if n > 9 {
					n -= 9
				}
			}
			total += n
		}
		if total%10 != 0 {
			return "", i + 1
		}
	}
	if len(digits) != 48 {
		return "", 8
	}
	return digits, 0
}

func (a *api) openDisks(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Revision, Kind, Secret string
		Degraded               bool
	}
	if !read(w, r, &in) {
		return
	}
	resume := in.Kind == "resume"
	if in.Revision == "" || resume && (in.Secret != "" || in.Degraded) || !resume && (len(in.Secret) == 0 || len(in.Secret) > 1024 || in.Kind != "passphrase" && in.Kind != "recovery") {
		send(w, 400, failure{Error: "bad_request"})
		return
	}
	tries := &a.disks
	tries.mu.Lock()
	defer tries.mu.Unlock()
	p := a.watch.diskPlan(r.Context())
	if p.State == "unknown" || a.watch.Open == nil {
		fail(w, r, errHelperDown)
		return
	}
	if op := p.Operation; op != nil {
		if tries.operation == op.ID && tries.refund != nil && op.State != "opening" && op.State != "mounting" {
			if op.Problem != "wrong_secret" {
				tries.refund()
			}
			tries.refund = nil
		}
		if op.Revision == in.Revision && op.ID != "" {
			send(w, 202, op)
			return
		}
	}
	if p.State == "off" || resume != (p.State == "resume") || p.Mounted && !resume || p.Revision != in.Revision || in.Degraded != (p.Missing > 0) || in.Degraded && !p.Degraded {
		send(w, 409, failure{Error: "stale"})
		return
	}
	if in.Kind == "recovery" {
		if p.Recovery == "" {
			send(w, 400, failure{Error: "bad_request"})
			return
		}
		if p.Recovery == "groups" {
			value, group := checkedGroups(in.Secret)
			if group != 0 {
				send(w, 400, map[string]any{"error": "invalid_group", "group": group})
				return
			}
			in.Secret = value
		}
	}
	person, _, err := a.who(r)
	if err != nil || person == nil || person.Role != people.Owner {
		send(w, 401, failure{Error: "signin_needed"})
		return
	}
	refund, ok := take(w, r, tries.limit)
	if !ok {
		return
	}
	secret := []byte(in.Secret)
	in.Secret = ""
	defer clear(secret)
	op, err := a.watch.Open(unlock.WithOwner(r.Context(), person.ID), in.Revision, secret, in.Degraded)
	if errors.Is(err, unlock.ErrStale) {
		refund()
		send(w, 409, failure{Error: "stale"})
		return
	}
	if err != nil {
		fail(w, r, errHelperDown)
		return
	}
	tries.operation, tries.refund = op.ID, refund
	slog.Info("owner requested disk access", "owner", person.ID, "operation", op.ID)
	send(w, 202, op)
}

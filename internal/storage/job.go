package storage

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/tarikbc/KnurlOS/internal/file"
)

// The sender is the panel, never the browser. Only the local root peer can
// submit this type to the operation service. It is never written to disk.
type Request struct {
	Inspect             bool
	OwnerName           string
	Op                  string
	Intent              Intent
	ID                  string
	Actor               int64
	Expires             time.Time
	Secret, Next, Paper []byte
	Slide               bool
	Index               int
}

func (r *Request) Clear() { clear(r.Secret); clear(r.Next); clear(r.Paper) }

type Result struct {
	Inventory Inventory
	Job       *Receipt
	Plan      *Plan
	Preview   *PreviewResult
	Summary   *Summary
	Groups    []string
	Error     string
}
type Member struct {
	ID      string `json:"id"`
	Number  int    `json:"number"`
	Label   string `json:"label"`
	Missing bool   `json:"missing"`
}

// Only this allowlist goes to the owner. No tool output, filenames or keys.
type CareReport struct {
	State    string    `json:"state"`
	At       time.Time `json:"at"`
	Member   int       `json:"member,omitempty"`
	Problem  string    `json:"problem,omitempty"`
	File     string    `json:"file,omitempty"`
	Self     string    `json:"self,omitempty"`
	Recovery string    `json:"recovery,omitempty"`
	Repaired uint64    `json:"repaired,omitempty"`
	SelfAt   time.Time `json:"selfAt,omitzero"`
	KeyAt    time.Time `json:"keyAt,omitzero"`
}

type Summary struct {
	Care            *CareReport `json:"care,omitempty"`
	Copies          int         `json:"copies"`
	Used            uint64      `json:"used"`
	Free            uint64      `json:"free"`
	Verified        bool        `json:"verified"`
	LastCheck       time.Time   `json:"lastCheck,omitzero"`
	LastManualCheck time.Time   `json:"lastManualCheck,omitzero"`
	CanRestore      bool        `json:"canRestore"`
	RestoreOwner    string      `json:"restoreOwner,omitempty"`
	SettingsAt      time.Time   `json:"settingsAt,omitzero"`
	Paper           bool        `json:"paper"`
	Managed         bool        `json:"managed"`
	Members         []Member    `json:"members,omitempty"`
	Actions         []string    `json:"actions"`
}
type Receipt struct {
	ID       string    `json:"id"`
	Actor    int64     `json:"actor"`
	Action   string    `json:"action"`
	Phase    string    `json:"phase"`
	Step     string    `json:"step"`
	Problem  string    `json:"problem,omitempty"`
	Member   int       `json:"member,omitempty"`
	At       time.Time `json:"at"`
	Progress int       `json:"progress"`
}

const stateDir = "/var/lib/knurlos-storage"
const openLockDir = "/run/knurlos-open"

var jobID = regexp.MustCompile("^[A-Z2-7]{26}$")
var errChanged = errors.New("stale")
var errWorking = errors.New("busy")
var errJournal = errors.New("journal")
var errUnsupported = errors.New("unsupported")
var errAttention = errors.New("needs_review")
var errBad = errors.New("bad_request")

type journal struct {
	dir, lock string
	active    atomic.Bool
	mu        sync.Mutex
	wg        sync.WaitGroup
}

func newJournal(dir, lock string) *journal { return &journal{dir: dir, lock: lock} }

var jobs = newJournal(stateDir, openLockDir)

func Active() bool { return jobs.active.Load() }

func (j *journal) acquire() (*os.File, error) {
	if err := os.MkdirAll(j.lock, 0700); err != nil {
		return nil, errJournal
	}
	f, err := os.OpenFile(filepath.Join(j.lock, "lock"), os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, errJournal
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errWorking
	}
	return f, nil
}
func (j *journal) history() ([]Receipt, error) {
	data, err := os.ReadFile(filepath.Join(j.dir, "jobs.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	var h []Receipt
	if err != nil || json.Unmarshal(data, &h) != nil || len(h) > 256 {
		return nil, errJournal
	}
	for _, r := range h {
		if !jobID.MatchString(r.ID) || r.Actor < 1 || r.Phase == "" {
			return nil, errJournal
		}
	}
	return h, nil
}
func (j *journal) write(r Receipt) error {
	h, err := j.history()
	if err != nil {
		return err
	}
	r.At = time.Now().UTC()
	if len(h) > 0 && h[len(h)-1].ID == r.ID {
		h[len(h)-1] = r
	} else {
		h = append(h, r)
	}
	data, err := json.Marshal(h[max(0, len(h)-256):])
	if err != nil || file.Save(filepath.Join(j.dir, "jobs.json"), data) != nil {
		return errJournal
	}
	return nil
}
func running(s string) bool { return s == "running" || s == "verifying" || s == "confirmed" }
func (j *journal) observed(r Receipt) Receipt {
	if running(r.Phase) && !j.active.Load() {
		r.Phase = "needs_review"
		r.Problem = "interrupted"
	}
	return r
}
func (j *journal) latest() (*Receipt, error) {
	h, err := j.history()
	if err != nil || len(h) == 0 {
		return nil, err
	}
	r := j.observed(h[len(h)-1])
	return &r, nil
}
func (j *journal) find(id string, actor int64) (*Receipt, error) {
	h, err := j.history()
	if err != nil {
		return nil, err
	}
	for _, r := range slices.Backward(h) {
		if r.ID == id {
			if r.Actor != actor {
				return nil, errChanged
			}
			v := j.observed(r)
			return &v, nil
		}
	}
	return nil, nil
}

type stepKey struct{}
type operation struct {
	journal *journal
	current Receipt
	changed bool
}

func checkpoint(ctx context.Context, phase, step string, member, progress int) error {
	op, _ := ctx.Value(stepKey{}).(*operation)
	if op == nil || ctx.Err() != nil {
		return errJournal
	}
	if op.current.Step != "" && op.current.Step != "accepted" {
		if err := op.journal.mark(op.current.ID, op.current.Step, op.current.Member); err != nil {
			return err
		}
	}
	next := op.current
	next.Phase = phase
	next.Step = step
	next.Member = member
	next.Progress = progress
	if err := op.journal.write(next); err != nil {
		return err
	}
	op.current = next
	return nil
}
func beforeWrite(ctx context.Context, step string, member, progress int) error {
	if err := checkpoint(ctx, "running", step, member, progress); err != nil {
		return err
	}
	ctx.Value(stepKey{}).(*operation).changed = true
	return nil
}

// No tool output, commands or file names may become API errors.
func publicProblem(err error) string {
	if err == nil {
		return ""
	}
	s := err.Error()
	if ok, _ := regexp.MatchString("^[a-z][a-z_]{1,39}$", s); ok {
		return s
	}
	return "operation_failed"
}
func (j *journal) begin(ctx context.Context, p Plan, run func(context.Context, Plan) error) (Receipt, error) {
	return j.submit(ctx, p, run, false)
}
func (j *journal) submit(ctx context.Context, p Plan, run func(context.Context, Plan) error, resume bool) (Receipt, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if !jobID.MatchString(p.ID) || p.Actor < 1 {
		return Receipt{}, errBad
	}
	if r, err := j.find(p.ID, p.Actor); err != nil {
		return Receipt{}, err
	} else if r != nil && (!resume || r.Phase != "needs_review") {
		return *r, nil
	}
	if ctx.Err() != nil || !time.Now().Before(p.Expires) {
		return Receipt{}, errChanged
	}
	if j.active.Load() {
		return Receipt{}, errWorking
	}
	f, err := j.acquire()
	if err != nil {
		return Receipt{}, err
	}
	release := true
	defer func() {
		if release {
			f.Close()
		}
	}()
	last, err := j.latest()
	if err != nil {
		return Receipt{}, err
	}
	if resume {
		if last == nil || last.Actor != p.Actor || last.ID != p.ID || last.Phase != "needs_review" || last.Action != p.Intent.Action {
			return Receipt{}, errChanged
		}
		t, e := j.trail(p.ID)
		if e != nil || !t.same(p) {
			return Receipt{}, errBinding
		}
	} else if last != nil && (last.Phase == "needs_review" || last.Phase == "paused") {
		return Receipt{}, errAttention
	}
	r := Receipt{ID: p.ID, Actor: p.Actor, Action: p.Intent.Action, Phase: "confirmed", Step: "accepted", At: time.Now().UTC()}
	if resume {
		r.Step = last.Step
		r.Member = last.Member
		r.Progress = last.Progress
	} else if err := j.startTrail(p); err != nil {
		return Receipt{}, err
	}
	if err := j.write(r); err != nil {
		return Receipt{}, err
	}
	j.wg.Add(1)
	j.active.Store(true)
	release = false
	go func() {
		defer j.wg.Done()
		defer j.active.Store(false)
		defer f.Close()
		op := &operation{journal: j, current: r, changed: resume}
		work, cancel := context.WithTimeout(context.WithValue(context.Background(), stepKey{}, op), 7*24*time.Hour)
		defer cancel()
		err := run(work, p)
		result := op.current
		if err == nil {
			err = j.mark(result.ID, result.Step, result.Member)
		}
		if err != nil {
			result.Phase = "failed"
			result.Problem = publicProblem(err)
			if op.changed {
				result.Phase = "needs_review"
			}
		} else {
			result.Phase = "complete"
			result.Step = "done"
			result.Progress = 100
		}
		// A failed final save leaves a nonterminal record. The next observer
		// treats it as an interruption, never as permission to repeat a write.
		_ = j.write(result)
	}()
	return r, nil
}

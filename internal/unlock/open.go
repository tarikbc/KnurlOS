package unlock

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/tarikbc/KnurlOS/internal/file"
)

const runtimeDir = "/run/knurlos-open"
const proofPath = "/var/lib/knurlos-open/mirror"

var ErrStale = errors.New("disk selection changed")

type Progress struct {
	ID       string `json:"id"`
	Revision string `json:"revision"`
	State    string `json:"state"`
	Member   int    `json:"member,omitempty"`
	Problem  string `json:"problem,omitempty"`
}

type engine struct {
	history  string
	active   atomic.Bool
	dir      string
	discover func(context.Context) (Plan, error)
	open     func(context.Context, Member, []byte, bool) string
	close    func(Member)
	mount    func(context.Context, Plan, bool) string
	wait     sync.WaitGroup
	mu       sync.Mutex
}

var system = &engine{
	history:  "/var/lib/knurlos-open",
	dir:      runtimeDir,
	discover: func(ctx context.Context) (Plan, error) { return Discover(ctx, "/") },
	open:     openMember, close: closeMember, mount: mount,
}

func Active() bool { return system.active.Load() }

func Status(ctx context.Context) (Plan, error) {
	p, err := system.status(ctx)
	if err != nil || p.State == "off" {
		return p, err
	}
	states := map[string]string{}
	if p.Mounted {
		args := append([]string{"show", "--property=Id,ActiveState", Target}, p.Units...)
		data, err := exec.CommandContext(ctx, "systemctl", args...).Output()
		if err != nil {
			return Plan{}, err
		}
		for _, block := range strings.Split(string(data), "\n\n") {
			var name, state string
			for line := range strings.Lines(block) {
				if k, v, _ := strings.Cut(strings.TrimSpace(line), "="); k == "Id" {
					name = v
				} else if k == "ActiveState" {
					state = v
				}
			}
			states[name] = state
		}
	}
	p.services(states)
	return p, nil
}

func Open(ctx context.Context, revision string, secret []byte, degraded bool) (Progress, error) {
	return system.begin(ctx, revision, secret, degraded)
}
func (e *engine) last() (Progress, error) {
	var op Progress
	b, err := os.ReadFile(filepath.Join(e.dir, "state"))
	if errors.Is(err, os.ErrNotExist) {
		return op, nil
	}
	if err != nil || json.Unmarshal(b, &op) != nil {
		return op, ErrConfig
	}
	return op, nil
}
func (e *engine) save(op Progress) error {
	data, err := json.Marshal(op)
	if err != nil {
		return err
	}
	return file.Save(filepath.Join(e.dir, "state"), data)
}

func (e *engine) status(ctx context.Context) (Plan, error) {
	p, err := e.discover(ctx)
	if err != nil || p.State == "off" {
		return p, err
	}
	op, err := e.last()
	if err != nil {
		return Plan{}, err
	}
	if op.ID != "" {
		p.Operation = &op
		p.Revision = digest([]string{p.Revision, op.ID})
		if op.State == "opening" || op.State == "mounting" {
			// A crash releases the lock even if the last progress record survives.
			f, err := os.Open(filepath.Join(e.dir, "lock"))
			if err != nil {
				return Plan{}, err
			}
			defer f.Close()
			if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err == nil {
				op.State, op.Problem = "failed", "interrupted"
			} else if errors.Is(err, syscall.EWOULDBLOCK) {
				p.State = op.State
				p.Revision = op.Revision
			} else {
				return Plan{}, err
			}
		}
	}
	return p, nil
}

func (e *engine) begin(ctx context.Context, rev string, key []byte, degraded bool) (Progress, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(key) > 1024 || rev == "" {
		return Progress{}, ErrStale
	}
	lock, err := os.OpenFile(filepath.Join(e.dir, "lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return Progress{}, err
	}
	release := true
	defer func() {
		if release {
			lock.Close()
		}
	}()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			if op, err := e.last(); err == nil && op.ID != "" && op.Revision == rev {
				return op, nil
			}
		}
		return Progress{}, ErrStale
	}
	previous, err := e.last()
	if err != nil {
		return Progress{}, err
	}
	if previous.Revision == rev && previous.ID != "" {
		if previous.State == "opening" || previous.State == "mounting" {
			previous.State, previous.Problem = "failed", "interrupted"
		}
		return previous, nil
	}
	p, err := e.discover(ctx)
	if err != nil {
		return Progress{}, err
	}
	expected := p.Revision
	if previous.ID != "" {
		expected = digest([]string{expected, previous.ID})
	}
	// A retry can only finish a complete set of open mappings. There is
	// no key in this request, so it cannot open an additional member.
	resume := len(key) == 0
	if resume && (p.Missing != 0 || p.ReadOnly || p.State != "mount" && p.State != "open" || len(p.Members) == 0 || slices.ContainsFunc(p.Members, func(m Member) bool { return m.State != "open" })) {
		return Progress{}, ErrStale
	}
	if expected != rev || p.Mounted && !resume || p.State == "off" || degraded != (p.Missing != 0) || degraded && !p.Degraded {
		return Progress{}, ErrStale
	}
	op := Progress{ID: rand.Text(), Revision: rev, State: "opening"}
	actor := Owner(ctx)
	if err := e.record(op, actor); err != nil {
		return Progress{}, err
	}
	if err := e.save(op); err != nil {
		return Progress{}, err
	}
	secret := bytes.Clone(key)
	release = false
	e.active.Store(true)
	e.wait.Add(1)
	go func() {
		defer e.wait.Done()
		defer e.active.Store(false)
		defer lock.Close()
		defer clear(secret)
		work, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		problem := e.execute(work, p, secret, degraded, op, actor)
		if problem != "" {
			slog.Warn("disk operation failed", "operation", op.ID, "problem", problem)
		}
	}()
	return op, nil
}

func (e *engine) execute(ctx context.Context, p Plan, key []byte, degraded bool, op Progress, actor int64) (problem string) {
	var opened []Member
	defer func() {
		op.State = "done"
		if problem != "" {
			op.State, op.Problem = "failed", problem
			for _, m := range slices.Backward(opened) {
				e.close(m)
			}
		}
		if err := errors.Join(e.record(op, actor), e.save(op)); err != nil {
			slog.Error("cannot record the disk result")
		}
		slog.Info("disk operation", "operation", op.ID, "owner", actor, "member", op.Member, "result", op.State)
	}()
	for i, m := range p.Members {
		if m.State != "closed" {
			continue
		}
		op.Member = m.Number
		if e.save(op) != nil {
			return "hardware"
		}
		current, err := e.discover(ctx)
		if err != nil || current.proof != p.proof || len(current.Members) != len(p.Members) || current.Mounted || current.Missing != p.Missing || current.Members[i].Volume != m.Volume {
			return "stale"
		}
		if fault := e.open(ctx, m, key, degraded); fault != "" {
			return fault
		}
		opened = append(opened, m)
	}
	clear(key)
	op.State, op.Member = "mounting", 0
	if e.save(op) != nil {
		return "hardware"
	}
	return e.mount(ctx, p, degraded)
}

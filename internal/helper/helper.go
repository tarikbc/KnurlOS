// Package helper reads what only root can read. It has two actions, both only
// look, and only the panel may ask. It ends when nobody asks any more.
package helper

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/tarikbc/KnurlOS/internal/look"
	"github.com/tarikbc/KnurlOS/internal/storage"
	"github.com/tarikbc/KnurlOS/internal/unit"
	"github.com/tarikbc/KnurlOS/internal/unlock"
)

const (
	idleTime    = 5 * time.Minute
	groupTime   = 4 * time.Second                  // for one group
	waitTime    = groupTime + 300*time.Millisecond // so a group can still say itself that it was too slow
	healthTime  = 10 * time.Second
	keepTime    = 5 * time.Second // more phones do not cost more
	healthKeeps = time.Minute
)

// Run answers until ctx ends or nobody asked for some minutes. allow is the user
// of the panel.
func Run(ctx context.Context, l net.Listener, allow uint32) error {
	if err := unit.Ready(); err != nil {
		slog.Warn("systemd does not hear us", "error", err)
	}
	const root = "/"
	return run(ctx, l, allow, idleTime, newHelper(readers{
		root: root,
		disks: func(ctx context.Context) (look.Part[[]look.Storage], look.Part[[]look.Disk]) {
			stores, disks := look.Disks(ctx, root)
			storage.CareFacts(stores.Values)
			return stores, disks
		},
		health:   look.HealthOf,
		memory:   func() look.Part[look.Memory] { return look.Memories(root) },
		apps:     func(ctx context.Context) look.Part[[]look.App] { return look.Apps(ctx, root) },
		machines: func() look.Part[[]look.Machine] { return look.Machines(root) },
		jobs:     func(ctx context.Context) (look.Part[[]look.Job], look.Part[[]string]) { return look.Jobs(ctx, root) },
		appLog:   func(ctx context.Context, id string) ([]string, error) { return look.Log(ctx, root, id) },
		jobLog:   look.JobLog,
		hangs:    look.Hangs,
	}))
}

func run(ctx context.Context, l net.Listener, allow uint32, idle time.Duration, h *helper) error {
	s := &http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 5 * time.Second, MaxHeaderBytes: 8 << 10}
	s.SetKeepAlivesEnabled(false)
	ended := make(chan error, 1)
	go func() { ended <- s.Serve(&door{Listener: l, allow: allow, idle: idle, hangs: h.read.hangs}) }()
	select {
	case err := <-ended:
		if errors.Is(err, errIdle) {
			return nil
		}
		return err
	case <-ctx.Done():
		stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), waitTime+time.Second)
		defer cancel()
		return s.Shutdown(stop)
	}
}

/* ---------- Who may come in, and when to end ---------- */

var errIdle = errors.New("nobody asks")

// door lets only one user and root in. It ends when nobody came in for some time.
// Only the call that waits for the next question decides this, so no question
// comes in after the decision: systemd keeps it and starts the helper again.
type door struct {
	net.Listener
	allow  uint32
	idle   time.Duration
	hangs  func() bool // or nil
	inside atomic.Int32
}

func (d *door) Accept() (net.Conn, error) {
	for {
		if l, ok := d.Listener.(interface{ SetDeadline(time.Time) error }); ok {
			if err := l.SetDeadline(time.Now().Add(d.idle)); err != nil {
				return nil, err
			}
		}
		c, err := d.Listener.Accept()
		if errors.Is(err, os.ErrDeadlineExceeded) {
			// systemd waits for all our programs, so with one that hangs nobody
			// would answer for minutes, and then a second one would start.
			if d.inside.Load() > 0 || d.hangs != nil && d.hangs() {
				continue
			}
			return nil, errIdle
		}
		if err != nil {
			return nil, err
		}
		if user, err := userOf(c); err != nil || user != d.allow && user != 0 {
			slog.Warn("another user asked the helper", "user", user, "error", err)
			c.Close()
			continue
		}
		d.inside.Add(1)
		return &visitor{Conn: c, door: d}, nil
	}
}

type visitor struct {
	net.Conn
	door *door
	left atomic.Bool
}

func (v *visitor) Close() error {
	if v.left.CompareAndSwap(false, true) {
		v.door.inside.Add(-1)
	}
	return v.Conn.Close()
}

/* ---------- The two actions ---------- */

// readers are the functions of look. A test has its own.
type readers struct {
	root     string
	disks    func(context.Context) (look.Part[[]look.Storage], look.Part[[]look.Disk])
	health   func(context.Context, []look.Disk) look.Part[map[string]look.Health]
	memory   func() look.Part[look.Memory]
	apps     func(context.Context) look.Part[[]look.App]
	machines func() look.Part[[]look.Machine]
	jobs     func(context.Context) (look.Part[[]look.Job], look.Part[[]string])

	appLog, jobLog func(ctx context.Context, id string) ([]string, error)

	hangs func() bool // a program of ours does not end
}

type disks struct {
	storages look.Part[[]look.Storage]
	disks    look.Part[[]look.Disk]
}

type jobs struct {
	jobs     look.Part[[]look.Job]
	services look.Part[[]string]
}

type helper struct {
	read     readers
	disks    cell[disks]
	health   cell[look.Part[map[string]look.Health]]
	memory   cell[look.Part[look.Memory]]
	apps     cell[look.Part[[]look.App]]
	machines cell[look.Part[[]look.Machine]]
	jobs     cell[jobs]
}

func newHelper(r readers) *helper {
	h := &helper{read: r}
	h.disks.keep, h.disks.limit = keepTime, groupTime
	h.health.keep, h.health.limit = healthKeeps, healthTime
	h.memory.keep, h.memory.limit = keepTime, groupTime
	h.apps.keep, h.apps.limit = keepTime, groupTime
	h.machines.keep, h.machines.limit = keepTime, groupTime
	h.jobs.keep, h.jobs.limit = keepTime, groupTime
	return h
}

func (h *helper) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	switch {
	case path == "/events" && r.Method == http.MethodGet:
		h.events(w, r)
	case path == "/storage" && h.read.root == "/":
		storageRoute(w, r, func(ctx context.Context, in storage.Request) (storage.Result, error) {
			return AskStorage(ctx, storageSocket, in)
		})
	case path == "/open" && h.read.root == "/":
		openRequest(w, r, false)
	case path == "/unlock" && r.Method == http.MethodGet:
		ctx, cancel := context.WithTimeout(r.Context(), groupTime)
		defer cancel()
		var p unlock.Plan
		var err error
		if h.read.root == "/" {
			p, err = unlock.Status(ctx)
		} else {
			p, err = unlock.Discover(ctx, h.read.root)
		}
		if err != nil {
			p = unlock.Plan{State: "unknown"}
		}
		send(w, p)
	case path != "/look" && path != "/log":
		http.Error(w, "there is no such action", http.StatusNotFound)
	case r.Method != http.MethodGet:
		http.Error(w, "the helper only looks", http.StatusMethodNotAllowed)
	case path == "/look":
		send(w, h.look(r.Context()))
	default:
		h.log(w, r)
	}
}

func send(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Warn("the answer did not arrive", "error", err)
	}
}

// look reads all groups at the same time and waits only a short time for them.
func (h *helper) look(ctx context.Context) (f look.Facts) {
	ctx, cancel := context.WithTimeout(ctx, waitTime)
	defer cancel()
	f.Host, _ = os.Hostname()
	done := make(chan struct{})
	groups := []func(){
		func() { d := h.readDisks(ctx); f.Storages, f.Disks = d.storages, d.disks },
		func() { f.Health = h.readHealth(ctx) },
		func() {
			p, s := h.memory.get(ctx, always(h.read.memory))
			f.Memory = mark(p, s)
		},
		func() { f.Apps = h.readApps(ctx) },
		func() {
			p, s := h.machines.get(ctx, always(h.read.machines))
			f.Machines = mark(p, s)
		},
		func() { j := h.readJobs(ctx); f.Jobs, f.Services = j.jobs, j.services },
	}
	for _, g := range groups {
		go func() { g(); done <- struct{}{} }()
	}
	for range groups {
		<-done // each one ends with ctx
	}
	f.HideOurs()
	f.Now = time.Now()
	return f
}

func always[T any](read func() T) func(context.Context) (T, bool) {
	return func(context.Context) (T, bool) { return read(), true }
}

func (h *helper) readDisks(ctx context.Context) disks {
	d, s := h.disks.get(ctx, func(ctx context.Context) (d disks, ok bool) {
		d.storages, d.disks = h.read.disks(ctx)
		return d, true
	})
	return disks{mark(d.storages, s), mark(d.disks, s)}
}

func (h *helper) readHealth(ctx context.Context) look.Part[map[string]look.Health] {
	p, s := h.health.get(ctx, func(ctx context.Context) (p look.Part[map[string]look.Health], ok bool) {
		d := h.readDisks(ctx).disks
		if d.Problem != "" {
			return look.Part[map[string]look.Health]{At: d.At, Problem: d.Problem}, false
		}
		return h.read.health(ctx, d.Values), true
	})
	return mark(p, s)
}

func (h *helper) readApps(ctx context.Context) look.Part[[]look.App] {
	p, s := h.apps.get(ctx, func(ctx context.Context) (look.Part[[]look.App], bool) { return h.read.apps(ctx), true })
	return mark(p, s)
}

func (h *helper) readJobs(ctx context.Context) jobs {
	j, s := h.jobs.get(ctx, func(ctx context.Context) (j jobs, ok bool) {
		j.jobs, j.services = h.read.jobs(ctx)
		return j, true
	})
	return jobs{mark(j.jobs, s), mark(j.services, s)}
}

// mark says why there are no new values. The values that we had stay, with their
// own time: a disk that was bad a minute ago is not good because it hangs now.
// Somebody can set the clock after a look, so the time comes from its age.
func mark[T any](p look.Part[T], s state) look.Part[T] {
	now := time.Now()
	if s == first {
		return look.Part[T]{At: now, Problem: look.Reading}
	}
	if s == late {
		p.Problem = look.Timeout
	}
	if p.At.IsZero() {
		p.At = now
	}
	p.At = now.Add(-now.Sub(p.At))
	return p
}

// log gives the last lines of an app or a job that we know from a look. Another
// name does not go further.
func (h *helper) log(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*waitTime)
	defer cancel()
	question := r.URL.Query()
	var lines []string
	err := ErrUnknown
	name := question.Get("app")
	if name != "" {
		for _, a := range h.readApps(ctx).Values {
			if a.ID == name && a.Speaker != "" {
				lines, err = h.read.appLog(ctx, a.Speaker)
			}
		}
	} else if name = question.Get("job"); strings.HasSuffix(name, ".service") {
		if slices.ContainsFunc(h.readJobs(ctx).jobs.Values, func(j look.Job) bool { return j.ID == name }) {
			lines, err = h.read.jobLog(ctx, name)
		}
	}
	switch {
	case errors.Is(err, ErrUnknown):
		http.Error(w, "there is no such app or job", http.StatusNotFound)
	case err != nil:
		// The error is from the program that read the lines, it has none of them.
		slog.Error("the last lines cannot be read", "of", name, "error", err)
		http.Error(w, "the lines cannot be read", http.StatusBadGateway)
	default:
		slog.Info("the last lines were read", "of", name)
		send(w, lines)
	}
}

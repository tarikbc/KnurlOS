package panel

import (
	"context"
	"github.com/tarikbc/KnurlOS/internal/alert"
	"github.com/tarikbc/KnurlOS/internal/look"
	"github.com/tarikbc/KnurlOS/internal/people"
	"github.com/tarikbc/KnurlOS/internal/unlock"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

type noticeGate struct {
	gate
	enabled  atomic.Bool
	messages chan alert.Change
}

func (g *noticeGate) AlertsEnabled(context.Context) (bool, error) { return g.enabled.Load(), nil }
func (g *noticeGate) Deliver(ctx context.Context, c alert.Change) error {
	select {
	case g.messages <- c:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func TestAlertObserver(t *testing.T) {
	g := &noticeGate{messages: make(chan alert.Change, 5)}
	s, err := people.Open(filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var reads atomic.Int32
	var open atomic.Bool
	w := &watch{store: s, Source: Source{Address: g, Unlock: func(ctx context.Context) (unlock.Plan, error) {
		reads.Add(1)
		if open.Load() {
			return unlock.Plan{State: "open"}, nil
		}
		return unlock.Plan{State: "closed"}, nil
	}}}
	o := newObserver(w, g)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- o.Observe(ctx, o.live) }()
	quiet := func() {
		t.Helper()
		select {
		case m := <-g.messages:
			t.Fatal("unexpected", m)
		case <-time.After(80 * time.Millisecond):
		}
	}
	want := func(tr string) alert.Change {
		t.Helper()
		select {
		case m := <-g.messages:
			if m.Transition != tr || m.Key != "storage.locked" {
				t.Fatal(m)
			}
			return m
		case <-time.After(2 * time.Second):
			t.Fatal("no", tr)
		}
		return alert.Change{}
	}
	quiet()
	if reads.Load() != 0 {
		t.Fatal("asked about disks before consent")
	}
	g.enabled.Store(true)
	o.Refresh()
	first := want("open")
	o.Live(nil, look.Facts{}, &unlock.Plan{State: "closed"}, time.Now())
	quiet()
	o.Live(nil, look.Facts{}, &unlock.Plan{State: "unknown"}, time.Now())
	quiet()
	open.Store(true)
	o.Live(nil, look.Facts{}, &unlock.Plan{State: "open"}, time.Now())
	if m := want("resolved"); m.ID != first.ID {
		t.Fatal("wrong replacement")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestAlertDeadlines(t *testing.T) {
	now := time.Now()
	jobs := []look.Job{{ID: "copy", End: now.Add(-2 * time.Hour), Every: (2 * time.Hour).Milliseconds(), Result: "ok"}}
	if got := jobDeadline(jobs, now); got.Before(now.Add(2*time.Hour)) || got.After(now.Add(2*time.Hour+time.Second)) {
		t.Fatal(got)
	}
	jobs[0].Timer = "off"
	if !jobDeadline(jobs, now).IsZero() {
		t.Fatal("inactive timer woke the panel")
	}
}

func TestAlertStartup(t *testing.T) {
	g := &noticeGate{messages: make(chan alert.Change, 2)}
	g.enabled.Store(true)
	r := startWith(t, Source{Address: g, Unlock: func(context.Context) (unlock.Plan, error) { return unlock.Plan{State: "closed"}, nil }})
	select {
	case msg := <-g.messages:
		if msg.Key != "storage.locked" || msg.Transition != "open" {
			t.Fatal(msg)
		}
	case <-time.After(time.Second):
		t.Fatal("no lock alert at boot")
	}
	r.stop()
	if err := r.wait(t); err != nil {
		t.Fatal(err)
	}
}

func TestAlertEventBeforeDeadline(t *testing.T) {
	g := &noticeGate{messages: make(chan alert.Change, 2)}
	g.enabled.Store(true)
	store, err := people.Open(filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	first := make(chan struct{})
	var reads atomic.Int32
	w := &watch{store: store, Source: Source{Address: g, Events: func(ctx context.Context, kind string) (f look.Facts, err error) {
		if kind != "jobs" {
			return
		}
		j := look.Job{ID: "weekly", End: time.Now(), Every: 86400000, Result: "ok"}
		if reads.Add(1) == 1 {
			close(first)
		} else {
			j.Result = "failed"
		}
		f.Jobs = part(time.Now(), []look.Job{j})
		return
	}}}
	o := newObserver(w, g)
	o.events = func(ctx context.Context, out chan<- string) {
		select {
		case <-first:
			out <- "jobs"
		case <-ctx.Done():
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	end := make(chan error, 1)
	go func() { end <- o.Observe(ctx, o.live) }()
	defer func() { cancel(); <-end }()
	select {
	case c := <-g.messages:
		if c.Key != "job.failed" {
			t.Error(c)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the prior deadline hid an earlier failure")
	}
}

func TestAlertSources(t *testing.T) {
	for _, c := range []struct{ dir, name, kind string }{
		{"/run/udev/data", "b8:0", "disks"},
		{"/run/udev/data", "c7:1", ""},
		{"/run/systemd/units", "invocation:copy.service", "jobs"},
		{"/run/systemd/units", "invocation:knurlos-helper.service", ""},
		{"/run/systemd/units", "invocation:knurlos-open.service", "disks"},
		{"/var/lib/knurlos-jobs", "copy.json", "jobs"},
		{"/var/lib/smartmontools", "smartd.TEST.state", "health"},
		{"/var/lib/knurlos-jobs", "copy.tmp", ""},
	} {
		if got := sourceOf(c.dir, c.name); got != c.kind {
			t.Errorf("%q %q: %q, want %q", c.dir, c.name, got, c.kind)
		}
	}
}

func TestOldAnswerCannotReopenAlert(t *testing.T) {
	g := &noticeGate{messages: make(chan alert.Change, 5)}
	store, err := people.Open(filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	o := newObserver(&watch{store: store}, g)
	at := time.Now().Add(-time.Second)
	for _, s := range []alert.Snapshot{
		{At: at, Lock: "closed"},
		{At: at.Add(time.Second), Lock: "open"},
		{At: at, Lock: "closed"},
	} {
		if err := o.dispatch(t.Context(), s); err != nil {
			t.Fatal(err)
		}
	}
	if len(g.messages) != 2 {
		t.Fatal("late response replaced newer evidence", len(g.messages))
	}
}

func TestAlertOptOutRetiresIncidents(t *testing.T) {
	g := &noticeGate{messages: make(chan alert.Change, 2)}
	store, err := people.Open(filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	w := &watch{store: store, Source: Source{Address: g}}
	o := newObserver(w, g)
	if err := o.dispatch(t.Context(), alert.Snapshot{At: time.Now(), Lock: "closed"}); err != nil {
		t.Fatal(err)
	}
	<-g.messages
	// The panel restarted while nobody had an active channel.
	ctx, cancel := context.WithCancel(t.Context())
	end := make(chan error, 1)
	go func() { end <- o.Observe(ctx, o.live) }()
	defer func() { cancel(); <-end }()
	for until := time.Now().Add(time.Second); time.Now().Before(until); time.Sleep(15 * time.Millisecond) {
		all, err := store.Incidents(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(all) == 0 {
			return
		}
	}
	t.Fatal("a new subscriber would receive a recovery for an old incident")
}

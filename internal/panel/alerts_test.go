package panel

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tarikbc/KnurlOS/internal/alert"
	"github.com/tarikbc/KnurlOS/internal/delivery"
	"github.com/tarikbc/KnurlOS/internal/judge"
	"github.com/tarikbc/KnurlOS/internal/look"
	"github.com/tarikbc/KnurlOS/internal/people"
	"github.com/tarikbc/KnurlOS/internal/unlock"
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
		{"/run/systemd/units", "invocation:knurlos-care.service", "disks"},
		{"/run/systemd/units", "invocation:knurlos-storage.service", "disks"},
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

// The observer used to drain and discard the first live read before its
// initial consent check. An unknown boot read must not lose that evidence.
func TestFirstLiveAlertAtBoot(t *testing.T) {
	g := &noticeGate{messages: make(chan alert.Change, 8)}
	g.enabled.Store(true)
	store, err := people.Open(filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	w := &watch{store: store, Source: Source{Address: g, Unlock: func(context.Context) (unlock.Plan, error) { return unlock.Plan{State: "unknown"}, nil }}}
	o := newObserver(w, g)
	o.Live(nil, look.Facts{}, &unlock.Plan{State: "closed"}, time.Now())
	ctx, cancel := context.WithCancel(t.Context())
	end := make(chan error, 1)
	go func() { end <- o.Observe(ctx, o.live) }()
	defer func() { cancel(); <-end }()
	select {
	case c := <-g.messages:
		if c.Key != "storage.locked" {
			t.Fatal(c)
		}
	case <-time.After(time.Second):
		t.Fatal("first alert lost before consent check")
	}
}

// A gate remembers pending recipients after its short retry batch ends.
// The next delivery must follow a fresh read, never a stale queue entry.
type replayNoticeGate struct {
	noticeGate
	pending     atomic.Pointer[delivery.Change]
	replacement atomic.Bool
}

func (g *replayNoticeGate) ReplayStatus(context.Context) (delivery.Replay, error) {
	s := delivery.Replay{Refresh: g.replacement.Swap(false)}
	if c := g.pending.Load(); c != nil {
		s.Pending = []delivery.Change{*c}
	}
	return s, nil
}

func TestAlertPendingAndReplacement(t *testing.T) {
	for _, action := range []string{"outage", "410-and-confirm", "already-open", "resolution"} {
		t.Run(action, func(t *testing.T) {
			store, err := people.Open(filepath.Join(t.TempDir(), "panel.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			g := &replayNoticeGate{noticeGate: noticeGate{messages: make(chan alert.Change, 10)}}
			g.enabled.Store(true)
			state := "closed"
			if action == "already-open" || action == "resolution" {
				state = "open"
			}
			at := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
			c := alert.Changes(nil, alert.Snapshot{At: at, Lock: "closed"}, at)[0]
			if action == "resolution" {
				c.Transition = "resolved"
			}
			if err := store.RecordAlert(t.Context(), c); err != nil {
				t.Fatal(err)
			}
			if action == "410-and-confirm" {
				g.replacement.Store(true)
			} else {
				g.pending.Store(&c)
			}
			var reads atomic.Int32
			w := &watch{store: store, Source: Source{Address: g, Unlock: func(context.Context) (unlock.Plan, error) { reads.Add(1); return unlock.Plan{State: state}, nil }}}
			o := newObserver(w, g)
			ctx, cancel := context.WithCancel(t.Context())
			end := make(chan error, 1)
			go func() { end <- o.Observe(ctx, o.live) }()
			defer func() { cancel(); <-end }()
			select {
			case got := <-g.messages:
				if reads.Load() == 0 || got.ID != c.ID {
					t.Fatal("no fresh check", got)
				}
				if action == "already-open" {
					if got.Transition != "resolved" || !got.At.After(at) {
						t.Fatal("replayed a stale lock", got)
					}
				} else if got.Transition != c.Transition || !got.At.Equal(c.At) {
					t.Fatal("new incident for a retry", got)
				}
			case <-time.After(time.Second):
				t.Fatal("the observer ignored pending delivery or the replacement phone")
			}
		})
	}
}

// The gate's tests exercise three network failures. This receiver exposes
// that same pending state after the first batch. No page or kernel event
// wakes the observer during the outage.
type interruptedGate struct {
	replayNoticeGate
	first atomic.Bool
}

func (g *interruptedGate) Deliver(ctx context.Context, c alert.Change) error {
	if !g.first.Swap(true) {
		g.pending.Store(&c)
	} else {
		g.pending.Store(nil)
	}
	return g.noticeGate.Deliver(ctx, c)
}

func TestAlertReconnectWithoutOpenPage(t *testing.T) {
	for _, after := range []string{"closed", "open"} {
		t.Run(after, func(t *testing.T) {
			store, err := people.Open(filepath.Join(t.TempDir(), "panel.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			g := &interruptedGate{}
			g.enabled.Store(true)
			g.messages = make(chan alert.Change, 10)
			var reads atomic.Int32
			w := &watch{store: store, Source: Source{Address: g, Unlock: func(context.Context) (unlock.Plan, error) {
				switch reads.Add(1) {
				case 1:
					return unlock.Plan{State: "closed"}, nil
				case 2:
					return unlock.Plan{State: "unknown"}, nil
				}
				return unlock.Plan{State: after}, nil
			}}}
			o := newObserver(w, g)
			o.retryEvery = 20 * time.Millisecond
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan error, 1)
			go func() { done <- o.Observe(ctx, o.live) }()
			defer func() { cancel(); <-done }()
			next := func() alert.Change {
				t.Helper()
				select {
				case c := <-g.messages:
					return c
				case <-time.After(2 * time.Second):
					t.Fatal("missing delivery")
				}
				return alert.Change{}
			}
			first, second := next(), next()
			if reads.Load() < 3 || first.ID != second.ID {
				t.Fatal("missing fresh evidence", first, second)
			}
			if after == "closed" && (second.Transition != "open" || !second.At.Equal(first.At)) {
				t.Fatal("duplicated incident", second)
			}
			if after == "open" && (second.Transition != "resolved" || !second.At.After(first.At)) {
				t.Fatal("replayed a cleared fault", second)
			}
			select {
			case c := <-g.messages:
				t.Fatal("extra transition", c)
			case <-time.After(130 * time.Millisecond):
			}
			if reads.Load() != 3 {
				t.Fatal("continued to poll after delivery", reads.Load())
			}
		})
	}
}

func TestAlertReplacementWithoutOptOut(t *testing.T) {
	g := &replayNoticeGate{noticeGate: noticeGate{messages: make(chan alert.Change, 5)}}
	g.enabled.Store(true)
	store, err := people.Open(filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	w := &watch{store: store, Source: Source{Address: g, Unlock: func(context.Context) (unlock.Plan, error) { return unlock.Plan{State: "closed"}, nil }}}
	o := newObserver(w, g)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- o.Observe(ctx, o.live) }()
	defer func() { cancel(); <-done }()
	next := func() alert.Change {
		t.Helper()
		select {
		case c := <-g.messages:
			return c
		case <-time.After(2 * time.Second):
			t.Fatal("missing delivery")
		}
		return alert.Change{}
	}
	one := next()
	// The old endpoint replied 410. The owner has already confirmed a
	// replacement before the panel's next check. Enabled stays true.
	g.replacement.Store(true)
	o.Refresh()
	two := next()
	if one.ID != two.ID || !one.At.Equal(two.At) {
		t.Fatal("the warning changed during re-enrollment", one, two)
	}
	o.Live(nil, look.Facts{}, &unlock.Plan{State: "closed"}, time.Now())
	select {
	case c := <-g.messages:
		t.Fatal("extra delivery", c)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestAlertReplacementWaitsForEvidence(t *testing.T) {
	store, err := people.Open(filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	prior := time.Now().Add(-time.Minute).Truncate(time.Millisecond)
	c := alert.Changes(nil, alert.Snapshot{At: prior, Lock: "closed"}, prior)[0]
	if err := store.RecordAlert(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	g := &replayNoticeGate{noticeGate: noticeGate{messages: make(chan alert.Change, 5)}}
	g.enabled.Store(true)
	g.replacement.Store(true)
	var checked atomic.Int32
	w := &watch{store: store, Source: Source{Address: g, Unlock: func(context.Context) (unlock.Plan, error) {
		if checked.Add(1) == 1 {
			return unlock.Plan{State: "unknown"}, nil
		}
		return unlock.Plan{State: "closed"}, nil
	}}}
	o := newObserver(w, g)
	o.retryEvery = 20 * time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- o.Observe(ctx, o.live) }()
	defer func() { cancel(); <-done }()
	select {
	case msg := <-g.messages:
		if msg.ID != c.ID || checked.Load() != 2 {
			t.Fatal("did not recheck", msg)
		}
	case <-time.After(time.Second):
		t.Fatal("the first unavailable read lost a replacement phone's warning")
	}
}

// A verified repair belongs in the panel. The owner needs one redacted
// incident if the check found damage with no usable copy.
func TestQuietDiskCare(t *testing.T) {
	now := time.Now()
	f := look.Facts{}
	f.Disks.At, f.Storages.At = now, now
	f.Disks.Values = []look.Disk{{ID: "device", Name: "Private serial"}}
	f.Storages.Values = []look.Storage{{ID: "account-data", Name: "Private name", Disks: []string{"device"}, Faults: map[string]uint64{"device": 1}}}
	o := newObserver(&watch{}, nil)
	take := func(care string, previous []alert.Incident) []alert.Change {
		f.Storages.Values[0].Care = care
		o.Live(judge.Judge(f, nil, now), f, nil, now)
		return alert.Changes(previous, <-o.live, now)
	}
	if got := take("", nil); len(got) != 1 || got[0].Severity != "warn" {
		t.Fatal("legacy counter changed", got)
	}
	for _, s := range []string{"running", "repaired"} {
		if got := take(s, nil); len(got) != 0 {
			t.Fatal(s, got)
		}
	}
	f.Storages.Values[0].Faults = nil
	got := take("damage", nil)
	if len(got) != 1 || got[0].Severity != "bad" || got[0].Key != "storage.faults" || strings.Contains(fmt.Sprint(got), "Private") {
		t.Fatal(got)
	}
	if more := take("damage", got); len(more) != 0 {
		t.Fatal("repeated warning", more)
	}
	if more := take("running", got); len(more) != 0 {
		t.Fatal("a new check cleared a fault", more)
	}
	if more := take("verified", got); len(more) != 1 || more[0].Transition != "resolved" {
		t.Fatal("verified fix did not clear the incident", more)
	}
}

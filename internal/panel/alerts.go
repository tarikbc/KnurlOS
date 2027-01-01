package panel

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/tarikbc/KnurlOS/internal/alert"
	"github.com/tarikbc/KnurlOS/internal/delivery"
	"github.com/tarikbc/KnurlOS/internal/judge"
	"github.com/tarikbc/KnurlOS/internal/look"
	"github.com/tarikbc/KnurlOS/internal/unlock"
)

// transitionGate only accepts redacted transitions. The panel never needs the
// addresses or credentials to send them.
type transitionGate interface {
	AlertsEnabled(context.Context) (bool, error)
	Deliver(context.Context, alert.Change) error
}

// Observer serializes the page, kernel and timer inputs. Nothing waits for
// network delivery in the HTTP request serving the page.
type Observer struct {
	server      *watch
	gate        transitionGate
	live        chan alert.Snapshot
	refresh     chan struct{}
	events      func(context.Context, chan<- string)
	lastDisk    time.Time
	lastJob     time.Time
	lastHealth  time.Time
	lastAddress time.Time
	lastLock    time.Time

	retryEvery time.Duration
	recheck    map[string]alert.Change
	queued     bool
}

func newObserver(w *watch, g transitionGate) *Observer {
	return &Observer{server: w, gate: g, live: make(chan alert.Snapshot, 1), refresh: make(chan struct{}, 1),
		retryEvery: 30 * time.Second, recheck: map[string]alert.Change{}}
}

func (o *Observer) Refresh() {
	select {
	case o.refresh <- struct{}{}:
	default:
	}
}

func (o *Observer) Live(findings []judge.Finding, f look.Facts, p *unlock.Plan, now time.Time) {
	s := alert.Snapshot{At: now, Lock: "off", AddressKnown: true}
	if p != nil {
		s.Lock = p.State
	}
	s.Facts = look.Facts{Disks: f.Disks, Storages: f.Storages, Health: f.Health, Jobs: f.Jobs}
	for _, a := range findings {
		if a.Key == "unseen" && strings.Contains(","+a.Values["what"]+",", ",address,") {
			s.AddressKnown = false
		}
		s.Findings = append(s.Findings, judge.Finding{Key: a.Key, About: a.About, Light: a.Light})
	}
	select {
	case o.live <- s:
	default:
		// A full queue needs a new look. There is no reason to retain old data.
		o.Refresh()
	}
}

// jobDeadline matches the judge's grace period for files. Systemd itself
// starts timer jobs. A skipped run is only known one minute later.
func jobDeadline(all []look.Job, now time.Time) (first time.Time) {
	for _, j := range all {
		if j.Timer == "off" || j.Timer == "stopped" {
			continue
		}
		due := j.Next.Add(time.Minute)
		if j.Timer == "" && j.Every > 0 {
			last := j.End
			if last.IsZero() {
				last = j.Start
			}
			step := time.Duration(j.Every) * time.Millisecond
			due = last.Add(step + step/2 + time.Hour + time.Second)
		}
		if due.After(now) && (first.IsZero() || due.Before(first)) {
			first = due
		}
	}
	return
}

func (o *Observer) startSources(ctx context.Context, events chan<- string) context.CancelFunc {
	work, stop := context.WithCancel(ctx)
	go o.events(work, events)
	return stop
}

// Observe starts at boot. The gate enables the event sources only when the
// owner has a delivery channel. A deadline causes a fresh read, never a
// decision from an old snapshot.
func (o *Observer) Observe(ctx context.Context, changes <-chan alert.Snapshot) error {
	events := make(chan string, 32)
	deadlines := map[string]time.Time{"settings": time.Now()}
	var stop context.CancelFunc
	defer func() {
		if stop != nil {
			stop()
		}
	}()
	enabled := false
	var input <-chan alert.Snapshot // hold the first live observation until we know consent
	replay, canReplay := o.gate.(interface {
		ReplayStatus(context.Context) (delivery.Replay, error)
	})
	delay := o.retryEvery
	for {
		var name string
		var at time.Time
		for kind, when := range deadlines {
			if !when.IsZero() && (at.IsZero() || when.Before(at)) {
				name, at = kind, when
			}
		}
		var timer <-chan time.Time
		if !at.IsZero() {
			timer = time.After(time.Until(at))
		}
		var sample alert.Snapshot
		select {
		case <-ctx.Done():
			return nil
		case <-o.refresh:
			deadlines["settings"] = time.Now()
			continue
		case kind := <-events:
			due := time.Now().Add(time.Second)
			if kind == "all" {
				kind = "settings"
			}
			if enabled && (deadlines[kind].IsZero() || deadlines[kind].After(due)) {
				deadlines[kind] = due
			}
			continue
		case s, ok := <-input:
			if !ok {
				return nil
			}
			if !enabled {
				continue
			}
			sample = s
		case <-timer:
			delete(deadlines, name)
			if name == "settings" || name == "replay" {
				call, cancel := context.WithTimeout(ctx, addressTime)
				on, err := o.gate.AlertsEnabled(call)
				cancel()
				if err != nil {
					deadlines["settings"] = time.Now().Add(30 * time.Second)
					continue
				}
				if on && !enabled && o.events != nil {
					stop = o.startSources(ctx, events)
				}
				enabled = on
				input = changes
				if name == "settings" || !enabled {
					clear(deadlines)
				}
				if !enabled {
					clear(o.recheck)
					delay = o.retryEvery
					// A future subscriber should hear about current incidents,
					// never the recovery of one that predated their consent.
					if err := o.server.store.RetireAlerts(ctx); err != nil && ctx.Err() == nil {
						deadlines["settings"] = time.Now().Add(30 * time.Second)
					}
					if stop != nil {
						stop()
						stop = nil
					}
					continue
				}
				if name == "settings" {
					for _, kind := range []string{"disks", "jobs", "address"} {
						deadlines[kind] = time.Now()
					}
				}
				if canReplay {
					call, cancel := context.WithTimeout(ctx, addressTime)
					status, err := replay.ReplayStatus(call)
					cancel()
					if err != nil || o.scheduleChecks(ctx, status, deadlines) != nil || len(o.recheck) > 0 {
						deadlines["replay"] = time.Now().Add(delay)
						delay = min(5*time.Minute, 2*delay)
					} else {
						delay = o.retryEvery
					}
				}
				continue
			}
			var next time.Time
			var err error
			sample, next, err = o.observeSource(ctx, name)
			if err != nil {
				if ctx.Err() == nil {
					deadlines[name] = time.Now().Add(time.Minute)
				}
				continue
			}
			if !next.IsZero() {
				deadlines[name] = next
			}
		}
		if !sample.Facts.Jobs.At.IsZero() && sample.Facts.Jobs.Problem == "" {
			if next := jobDeadline(sample.Facts.Jobs.Values, time.Now()); !next.IsZero() && (deadlines["jobs"].IsZero() || deadlines["jobs"].After(next)) {
				deadlines["jobs"] = next
			}
		}
		o.queued = false
		if err := o.dispatch(ctx, sample); err != nil && ctx.Err() == nil {
			// Recheck the facts on retry. A failure may have cleared meanwhile.
			deadlines["settings"] = time.Now().Add(30 * time.Second)
		}
		if o.queued && canReplay && deadlines["replay"].IsZero() {
			deadlines["replay"] = time.Now().Add(o.retryEvery)
		}
	}
}

// The gate owns the destination-specific delivery state. Retry only the
// relevant readers. In particular, an offline phone never causes a SMART
// read just because a lock notification is waiting.
func (o *Observer) scheduleChecks(ctx context.Context, status delivery.Replay, deadlines map[string]time.Time) error {
	check := func(c alert.Change) {
		if old, ok := o.recheck[c.ID]; ok && old.At.After(c.At) {
			return
		}
		o.recheck[c.ID] = c
		source := "disks"
		switch {
		case strings.HasPrefix(c.Key, "job."):
			source = "jobs"
		case strings.HasPrefix(c.Key, "address."):
			source = "address"
		case c.Key == "disk.failing" || c.Key == "disk.old" || c.Key == "disk.hot":
			source = "health"
		}
		deadlines[source] = time.Now()
	}
	// A newly confirmed phone can arrive while the helper is restarting.
	// A missing observation must not consume the request to recheck it.
	for _, c := range o.recheck {
		check(c)
	}
	if status.Refresh {
		active, err := o.server.store.Incidents(ctx)
		if err != nil {
			return err
		}
		for _, c := range active {
			check(c)
		}
	}
	for _, c := range status.Pending {
		check(c)
	}
	return nil
}

func (o *Observer) observeSource(ctx context.Context, kind string) (s alert.Snapshot, next time.Time, err error) {
	w := o.server
	s.Lock = "unknown"
	if kind == "address" {
		a, err := w.addressNow(ctx)
		if err != nil {
			return s, next, err
		}
		s.At = time.Now()
		s.AddressKnown = true
		s.Findings = judge.Address(a, s.At)
		for _, due := range []time.Time{a.Until.Add(-10 * 24 * time.Hour), a.Until, a.Next} {
			if due.After(s.At) && (next.IsZero() || due.Before(next)) {
				next = due
			}
		}
		return s, next, nil
	}
	var known []judge.Known
	if w.Events != nil {
		f, err := w.Events(ctx, kind)
		if err != nil {
			return s, next, err
		}
		s.Facts = f
	}
	if kind != "jobs" {
		s.Lock = w.diskPlan(ctx).State
		known, err = w.store.Known(ctx)
		if err != nil {
			return s, next, err
		}
	}
	s.At = time.Now()
	s.Findings = judge.Judge(s.Facts, known, s.At)
	return s, next, nil
}

// The helper can answer two page requests in reverse order. A broad answer
// from before an event must not reopen that event or hide a real fault.
// Track each source separately and allow a wall-clock correction.
func older(last *time.Time, at, now time.Time) bool {
	if at.IsZero() || at.After(now.Add(5*time.Second)) {
		return true
	}
	if at.Before(*last) && !last.After(now.Add(5*time.Second)) {
		return true
	}
	*last = at
	return false
}

func (o *Observer) dispatch(ctx context.Context, s alert.Snapshot) error {
	now := time.Now()
	if s.Lock != "unknown" && older(&o.lastLock, s.At, now) {
		s.Lock = "unknown"
	}
	if s.AddressKnown && older(&o.lastAddress, s.At, now) {
		s.AddressKnown = false
	}
	if older(&o.lastJob, s.Facts.Jobs.At, now) {
		s.Facts.Jobs.Problem = look.Unreadable
	}
	if older(&o.lastDisk, s.Facts.Disks.At, now) {
		s.Facts.Disks.Problem = look.Unreadable
	}
	if older(&o.lastHealth, s.Facts.Health.At, now) {
		s.Facts.Health.Problem = look.Unreadable
	}
	previous, err := o.server.store.Incidents(ctx)
	if err != nil {
		return err
	}
	for _, c := range alert.Recheck(previous, o.recheck, s, now.Truncate(time.Millisecond)) {
		call, cancel := context.WithTimeout(ctx, addressTime)
		err = o.gate.Deliver(call, c)
		cancel()
		if err != nil {
			return err
		}
		o.queued = true
		delete(o.recheck, c.ID)
		if err := o.server.store.RecordAlert(ctx, c); err != nil {
			slog.Warn("the panel could not save the alert transition")
			return err
		}
	}
	return nil
}

func sourceOf(dir, name string) string {
	switch dir {
	case "/run/udev/data":
		if strings.HasPrefix(name, "b") && strings.Contains(name, ":") {
			return "disks"
		}
	case "/run/systemd/units", "/etc/systemd/system":
		unit := strings.TrimPrefix(name, "invocation:")
		if unit == "knurlos-care.service" || unit == "knurlos-storage.service" || unit == "knurlos-open.service" || unit == "knurlos-data.target" || unit == "srv-knurl.mount" {
			return "disks"
		}
		if strings.HasPrefix(unit, "knurlos-") {
			return ""
		}
		if strings.HasSuffix(unit, ".service") || strings.HasSuffix(unit, ".timer") {
			return "jobs"
		}
	case "/var/lib/knurlos-jobs":
		if strings.HasSuffix(name, ".json") {
			return "jobs"
		}
	case "/var/lib/smartmontools":
		if strings.HasSuffix(name, ".state") {
			return "health"
		}
	case "/var/lib":
		switch name {
		case "smartmontools":
			return "health"
		case "knurlos-jobs":
			return "jobs"
		}
	}
	return ""
}

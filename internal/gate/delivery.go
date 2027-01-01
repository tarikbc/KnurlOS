package gate

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/mail"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"

	"github.com/tarikbc/KnurlOS/internal/delivery"
	"github.com/tarikbc/KnurlOS/internal/file"
)

// Only the gate has this file. The public types never contain credentials.
type recipient struct {
	Channel  delivery.Channel
	Settings delivery.Request
	Domain   string
	// Pending is the latest change for this recipient until the provider
	// accepts it. Active contains only warnings this recipient received.
	Pending map[string]delivery.Change `json:",omitempty"`
	Active  map[string]int64           `json:",omitempty"`
}

type vapidKeys struct{ PrivateKey, PublicKey string }
type settings struct {
	vapidKeys
	Recipients map[string]recipient
	SignalURL  string
	Newest     map[string]stamp `json:",omitempty"`
}

// The panel persists millisecond timestamps. A completion wins a tie.
type stamp struct {
	At       int64
	Resolved bool `json:",omitempty"`
}

type jobID struct{ channel, incident string }
type attempt struct {
	cancel context.CancelFunc
	at     time.Time
	flight chan struct{}
}

// Delivery has at most one pending change per incident and recipient.
// A restart does not resume network work until the panel checks fresh facts.
type Delivery struct {
	dir  string
	name func() string
	now  func() time.Time
	net  outbound

	mu        sync.Mutex
	config    settings
	persisted bool
	jobs      map[jobID]*attempt
	refresh   bool
	slots     chan struct{}
	closed    bool
	signal    *Signal
}

const maxRecipients = 32
const maxPending = 256

func newDelivery(dir string, name func() string) (*Delivery, error) {
	d := &Delivery{dir: dir, name: name, now: time.Now, net: internet(),
		slots: make(chan struct{}, 4), jobs: make(map[jobID]*attempt)}
	d.signal = &Signal{gate: d, wake: make(chan struct{}, 1), after: time.After}
	path := filepath.Join(dir, "delivery.json")
	st, err := os.Lstat(path)
	if !errors.Is(err, os.ErrNotExist) {
		if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 || st.Size() > 1<<20 {
			return nil, delivery.ErrUnavailable
		}
		b, err := os.ReadFile(path)
		if err != nil || json.Unmarshal(b, &d.config) != nil {
			return nil, delivery.ErrUnavailable
		}
		if d.config.SignalURL != "" && !validURL(d.config.SignalURL) {
			return nil, delivery.ErrUnavailable
		}
		for _, r := range d.config.Recipients {
			if !r.Channel.Confirmed.IsZero() {
				d.refresh = true
			}
			if r.Channel.Problem == "expired" {
				continue
			}
			if !validRecipient(r.Channel.Kind, r.Settings) {
				return nil, delivery.ErrUnavailable
			}
		}
	}
	d.persisted = d.config.PrivateKey != ""
	if d.config.Recipients == nil {
		d.config.Recipients = make(map[string]recipient)
	}
	if d.config.PrivateKey == "" && d.config.PublicKey == "" {
		d.config.PrivateKey, d.config.PublicKey, err = webpush.GenerateVAPIDKeys()
		if err != nil {
			return nil, delivery.ErrUnavailable
		}
	}
	raw, err := base64.RawURLEncoding.DecodeString(d.config.PrivateKey)
	key, errKey := ecdh.P256().NewPrivateKey(raw)
	if err != nil || errKey != nil || base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes()) != d.config.PublicKey {
		return nil, delivery.ErrUnavailable
	}
	return d, nil
}

func (d *Delivery) close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.closed = true
	select {
	case d.signal.wake <- struct{}{}:
	default:
	}
	for _, j := range d.jobs {
		j.cancel()
	}
	if d.signal.cancel != nil {
		d.signal.cancel()
	}
}

// The caller holds mu. Never report a configuration change before it is on disk.
func (d *Delivery) save(next settings) error {
	b, err := json.Marshal(next)
	if err != nil || len(b) > 1<<20 || file.Save(filepath.Join(d.dir, "delivery.json"), b) != nil {
		return delivery.ErrUnavailable
	}
	d.config = next
	d.persisted = true
	return nil
}

func (d *Delivery) update(id string, r recipient) error {
	next := d.config
	next.Recipients = maps.Clone(next.Recipients)
	if r.Channel.ID == "" {
		delete(next.Recipients, id)
	} else {
		next.Recipients[id] = r
	}
	return d.save(next)
}

func (d *Delivery) Alerts(context.Context) (delivery.Status, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	// The browser needs this key before it can create the subscription.
	// Persist it once, on demand, so a restart between the two calls is safe.
	if !d.persisted {
		if err := d.save(d.config); err != nil {
			return delivery.Status{}, err
		}
	}
	status := delivery.Status{PublicKey: d.config.PublicKey, Channels: []delivery.Channel{}}
	for _, id := range slices.Sorted(maps.Keys(d.config.Recipients)) {
		status.Channels = append(status.Channels, d.config.Recipients[id].Channel)
	}
	return status, nil
}
func (d *Delivery) AlertsEnabled(context.Context) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, r := range d.config.Recipients {
		if !r.Channel.Confirmed.IsZero() {
			return true, nil
		}
	}
	return false, nil
}

func validMail(value string) bool {
	a, err := mail.ParseAddress(value)
	if len(value) > 254 || err != nil || a.Address != value || strings.ContainsAny(value, "\r\n\x00") {
		return false
	}
	_, host, _ := strings.Cut(value, "@")
	return validHost(host)
}
func validRecipient(kind string, s delivery.Request) bool {
	switch kind {
	case "email":
		return validMail(s.To) && validMail(s.Username) && validHost(s.Host) && len(s.AppPassword) > 0 && len(s.AppPassword) <= 1024 && !strings.ContainsRune(s.AppPassword, 0)
	case "push":
		sub := s.Subscription
		secret, err := base64.RawURLEncoding.DecodeString(sub.Keys.Auth)
		if !validURL(sub.Endpoint) || err != nil || len(secret) != 16 {
			return false
		}
		key, err := base64.RawURLEncoding.DecodeString(sub.Keys.P256dh)
		if err != nil {
			return false
		}
		_, err = ecdh.P256().NewPublicKey(key)
		return err == nil
	}
	return false
}

func (d *Delivery) cancelChannel(id string) {
	for k, j := range d.jobs {
		if k.channel == id {
			j.cancel()
			delete(d.jobs, k)
		}
	}
}

func (d *Delivery) ChangeAlert(ctx context.Context, action string, in delivery.Request) (delivery.Channel, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return delivery.Channel{}, delivery.ErrUnavailable
	}
	id := in.ID
	r, ok := d.config.Recipients[id]
	switch action {
	case "subscribe", "email":
		// Keep only fields that belong to this operation. The gate never needs
		// the account password of the person who signed in.
		kind := "push"
		settings := delivery.Request{Subscription: in.Subscription}
		destination := "•••"
		domain := ""
		if action == "email" {
			kind = "email"
			settings = delivery.Request{To: in.To, Host: strings.TrimSuffix(in.Host, ":465"), Username: in.Username, AppPassword: in.AppPassword}
			_, host, _ := strings.Cut(in.To, "@")
			destination = "•••@" + host
		} else {
			domain = d.name()
			if !validHost(domain) {
				return delivery.Channel{}, delivery.ErrInvalid
			}
		}
		if !validRecipient(kind, settings) {
			return delivery.Channel{}, delivery.ErrInvalid
		}
		// A confirmation names one enrollment, not just an endpoint. Replace
		// the old ID atomically so a stale dialog cannot verify new credentials.
		id = rand.Text()
		if kind == "push" {
			// A short part of the local enrollment ID lets the owner tell devices
			// apart even though no part of a push capability URL may leave the gate.
			destination += " " + id[:6]
		}
		next := d.config
		next.Recipients = maps.Clone(next.Recipients)
		for old, rec := range next.Recipients {
			if rec.Channel.Kind == kind && (kind == "email" || rec.Settings.Subscription.Endpoint == settings.Subscription.Endpoint) {
				delete(next.Recipients, old)
			}
		}
		if len(next.Recipients) >= maxRecipients {
			for old, rec := range next.Recipients {
				if rec.Channel.Problem == "expired" {
					delete(next.Recipients, old)
					break
				}
			}
			if len(next.Recipients) >= maxRecipients {
				return delivery.Channel{}, delivery.ErrInvalid
			}
		}
		r = recipient{Channel: delivery.Channel{ID: id, Kind: kind, Destination: destination}, Settings: settings, Domain: domain}
		next.Recipients[id] = r
		previous := d.config.Recipients
		if err := d.save(next); err != nil {
			return delivery.Channel{}, err
		}
		for old := range previous {
			if _, kept := next.Recipients[old]; !kept {
				d.cancelChannel(old)
				d.refresh = true
			}
		}
	case "test", "confirm", "remove":
		if !ok {
			return delivery.Channel{}, delivery.ErrUnknown
		}
		if action == "remove" {
			if err := d.update(id, recipient{}); err != nil {
				return delivery.Channel{}, err
			}
			d.cancelChannel(id)
			d.refresh = true
			return delivery.Channel{}, nil
		}
		if r.Channel.Problem == "expired" {
			return delivery.Channel{}, delivery.ErrUnknown
		}
		if action == "confirm" {
			if r.Channel.Accepted.IsZero() || r.Channel.Problem != "" {
				return delivery.Channel{}, delivery.ErrInvalid
			}
			r.Channel.Confirmed = d.now()
			d.refresh = true
			return r.Channel, d.update(id, r)
		}
	default:
		return delivery.Channel{}, delivery.ErrInvalid
	}
	// Test on the caller's request. No delivery to a pending channel until
	// the person confirms receipt separately.
	k := jobID{channel: id}
	if running := d.jobs[k]; running != nil {
		running.cancel()
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	j := &attempt{cancel: cancel, at: d.now()}
	d.jobs[k] = j
	keys := d.config.vapidKeys
	d.mu.Unlock()
	problem := d.send(ctx, r, keys, notice("test", "", "/#home", j.at))
	d.mu.Lock()
	if d.jobs[k] != j {
		return delivery.Channel{}, delivery.ErrUnknown
	}
	delete(d.jobs, k)
	return d.record(id, j.at, problem, nil)
}

func (d *Delivery) record(id string, at time.Time, problem string, change *delivery.Change) (delivery.Channel, error) {
	r, ok := d.config.Recipients[id]
	if !ok {
		return delivery.Channel{}, delivery.ErrUnknown
	}
	if problem == "expired" || !r.Channel.Attempt.After(at) {
		r.Channel.Attempt = at
		r.Channel.Problem = problem
		if problem == "" {
			r.Channel.Accepted = d.now()
		}
	}
	if problem == "expired" {
		d.cancelChannel(id)
		r.Settings = delivery.Request{}
		r.Channel.Confirmed = time.Time{}
		r.Pending = nil
		r.Active = nil
		d.refresh = true
	} else if change != nil && problem == "" {
		r.Pending = maps.Clone(r.Pending)
		delete(r.Pending, change.ID)
		r.Active = maps.Clone(r.Active)
		if change.Transition == "open" {
			if r.Active == nil {
				r.Active = make(map[string]int64)
			}
			r.Active[change.ID] = change.At.UnixMilli()
		} else {
			delete(r.Active, change.ID)
		}
	}
	return r.Channel, d.update(id, r)
}

// ReplayStatus asks for evidence, never for a blind re-send. The panel can
// re-check one incident once even if it is pending for multiple recipients.
func (d *Delivery) ReplayStatus(_ context.Context) (delivery.Replay, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := delivery.Replay{Refresh: d.refresh, Pending: []delivery.Change{}}
	known := map[string]bool{}
	for _, r := range d.config.Recipients {
		if r.Channel.Confirmed.IsZero() {
			continue
		}
		for id, c := range r.Pending {
			if !known[id] {
				out.Pending = append(out.Pending, c)
				known[id] = true
			}
		}
	}
	d.refresh = false
	return out, nil
}

// Deliver queues only a known transition to a local destination. The queue
// never receives files, service output or display names.
func (d *Delivery) Deliver(ctx context.Context, change delivery.Change) error {
	if len(change.ID) != 32 || change.At.IsZero() || change.Transition != "open" && change.Transition != "resolved" ||
		!slices.Contains([]string{"/#home", "/#server/disks", "/#server/jobs", "/#server/address"}, change.Destination) {
		return delivery.ErrInvalid
	}
	if _, err := hex.DecodeString(change.ID); err != nil {
		return delivery.ErrInvalid
	}
	// A receiver may already have the warning but not yet have returned
	// its acceptance. Wait for that specific attempt before suppressing a
	// resolution. Never hold the mutex or wait for a retry timer here.
	d.mu.Lock()
	quiet := change.Key == "storage.locked" && change.Transition == "resolved"
	if change.Transition == "resolved" && !quiet {
		for id := range d.config.Recipients {
			if j := d.jobs[jobID{id, change.ID}]; j != nil && j.flight != nil {
				done := j.flight
				d.mu.Unlock()
				select {
				case <-done:
				case <-ctx.Done():
					return delivery.ErrUnavailable
				}
				d.mu.Lock()
			}
		}
	}

	defer d.mu.Unlock()
	if d.closed {
		return delivery.ErrUnavailable
	}
	// Do not displace a recovery with a delayed warning. Equality is
	// intentionally allowed here: an unserved destination may still need it.
	key := change.ID
	at := change.At.UnixMilli()
	resolved := change.Transition == "resolved"
	previous, known := d.config.Newest[key]
	if known && (at < previous.At || at == previous.At && previous.Resolved && !resolved) {
		return nil
	}
	next := d.config
	next.Recipients = maps.Clone(next.Recipients)
	var start, cancel []string
	pending := 0
	dirty := false
	for id, r := range next.Recipients {
		if r.Channel.Confirmed.IsZero() {
			continue
		}
		pending += len(r.Pending)
		prior, queued := r.Pending[key]
		sent, active := r.Active[key]
		// Always finish a lock incident silently. The person opening the
		// disks already sees the result. Do retire an undelivered warning.
		if quiet && active {
			r.Active = maps.Clone(r.Active)
			delete(r.Active, key)
			next.Recipients[id] = r
			dirty = true
		}
		if resolved && (!active || quiet) {
			// This recipient never received the opening warning.
			if queued {
				r.Pending = maps.Clone(r.Pending)
				delete(r.Pending, key)
				pending--
				dirty = true
				next.Recipients[id] = r
				cancel = append(cancel, id)
			}
			continue
		}
		if !resolved && active && sent >= at {
			continue
		}
		if queued && prior.At.UnixMilli() == at && prior.Transition == change.Transition {
			if d.jobs[jobID{id, key}] != nil {
				continue
			}
		} else {
			r.Pending = maps.Clone(r.Pending)
			if r.Pending == nil {
				r.Pending = make(map[string]delivery.Change)
			}
			r.Pending[key] = change
			if !queued {
				pending++
			}
			next.Recipients[id] = r
			dirty = true
		}
		start = append(start, id)
	}
	// Save every channel's pending transition in one commit before
	// acknowledging the observer. Never accept a partial fan-out.
	if pending > maxPending {
		return delivery.ErrUnavailable
	}
	if dirty || resolved && known && !previous.Resolved {
		next.Newest = maps.Clone(next.Newest)
		if next.Newest == nil {
			next.Newest = make(map[string]stamp)
		}
		if len(next.Newest) >= 1024 && !known {
			oldest := ""
			for id, s := range next.Newest {
				if s.Resolved && (oldest == "" || s.At < next.Newest[oldest].At) {
					oldest = id
				}
			}
			if oldest == "" {
				return delivery.ErrUnavailable
			}
			delete(next.Newest, oldest)
		}
		next.Newest[key] = stamp{At: at, Resolved: resolved}
		if err := d.save(next); err != nil {
			return err
		}
	}
	for _, id := range cancel {
		k := jobID{id, key}
		if old := d.jobs[k]; old != nil {
			old.cancel()
			delete(d.jobs, k)
		}
	}
	for _, id := range start {
		k := jobID{id, key}
		if old := d.jobs[k]; old != nil {
			old.cancel()
		}
		r := d.config.Recipients[id]
		ctx, stop := context.WithCancel(context.Background())
		j := &attempt{cancel: stop, at: change.At}
		d.jobs[k] = j
		go d.try(ctx, k, j, r, d.config.vapidKeys, r.Pending[key])
	}
	return nil
}

func (d *Delivery) try(ctx context.Context, k jobID, j *attempt, r recipient, keys vapidKeys, change delivery.Change) {
	defer j.cancel()
	defer func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.jobs[k] == j {
			delete(d.jobs, k)
		}
	}()
	message := notice(change.Transition, change.ID, change.Destination, change.At)
	// Only the observer knows whether a fault is still present. A failed
	// attempt stays pending. The next attempt requires fresh evidence.
	select {
	case <-ctx.Done():
		return
	case d.slots <- struct{}{}:
	}
	defer func() { <-d.slots }()
	d.mu.Lock()
	if d.jobs[k] != j || ctx.Err() != nil {
		d.mu.Unlock()
		return
	}
	j.flight = make(chan struct{})
	d.mu.Unlock()
	attemptCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	at := d.now()
	problem := d.send(attemptCtx, r, keys, message)
	cancel()
	d.mu.Lock()
	defer d.mu.Unlock()
	close(j.flight)
	j.flight = nil
	if d.jobs[k] != j || ctx.Err() != nil {
		return
	}
	// On a failed save the durable pending change remains authoritative.
	if _, err := d.record(k.channel, at, problem, &change); err != nil {
		slog.Warn("the gate could not save a delivery receipt")
	}
}

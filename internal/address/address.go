// Package address gives the server its safe address: a name in the domain of the
// owner, and a certificate for it that each browser trusts. It runs in the gate,
// because only the gate has the network.
package address

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/acme"

	"github.com/tarikbc/KnurlOS/internal/file"
	"github.com/tarikbc/KnurlOS/internal/home"
)

// Setting is what the owner chooses.
type Setting struct {
	Domain string `json:"domain"` // "nas.example.net"
	Token  string `json:"token"`  // for the company of the domain. It never leaves the gate again.
	Reach  string `json:"reach"`  // "private" (Meshnet, Tailscale) or "home"
}

// Status says how far the address is. It never has the token.
type Status struct {
	Domain  string `json:"domain,omitempty"`
	Reach   string `json:"reach,omitempty"`
	Private bool   `json:"private"`           // the server is in a private network now
	Network string `json:"network,omitempty"` // "Tailscale", "Meshnet", or "" for another one

	// Step is what it does now: "token", "name", "seen", "proof" or "done".
	Step string `json:"step,omitempty"`
	// Problem is why this step, or a new certificate, did not work: "token_wrong",
	// "token_weak", "zone_missing", "name_taken", "name_not_seen", "proof_failed",
	// "limit", "no_internet", "dns_down", "dns_refused" or "acme_down".
	Problem string `json:"problem,omitempty"`
	// Lost is why the finished address does not lead here now: "network" if the
	// private network is off, or one of the problems.
	Lost      string   `json:"lost,omitempty"`
	To        string   `json:"to,omitempty"`     // where a name leads that is taken
	Detail    string   `json:"detail,omitempty"` // what the other company said
	Conflicts []string `json:"conflicts,omitempty"`
	Revision  string   `json:"revision,omitempty"`

	Until time.Time `json:"until,omitzero"` // the end of the certificate
	Next  time.Time `json:"next,omitzero"`  // the next try
}

// Own is where this server can be reached.
type Own struct {
	Home, Private netip.Addr
	Network       string
}

// Config has the folder, and for tests all that is outside of the server.
type Config struct {
	Dir       string
	Home      netip.Addr // in place of the address that we find
	Directory string     // of the certificate company, if it is not Let's Encrypt

	Company http.RoundTripper                                        // to the company of the domain
	Issuer  http.RoundTripper                                        // to the certificate company
	Servers func(ctx context.Context, zone string) ([]string, error) // the name servers of a domain, with port
	Own     func() Own
	Now     func() time.Time

	Look     time.Duration // between two looks at our own addresses
	Ask      time.Duration // between two questions if the name is there
	Patience time.Duration // how long a new record may need
}

// Address does the work. Run has to run.
type Address struct {
	cfg  Config
	wake chan struct{}

	saving sync.Mutex // so that an older state never comes after a newer one
	mu     sync.Mutex
	memory memory
	cert   *issued
	number int                // of the setting, so that old work cannot change a new one
	cancel context.CancelFunc // ends the work of this moment

	follow struct { // only for Run
		tries int
		next  time.Time
	}
}

// memory is the file setting.json.
type memory struct {
	Setting
	State     Status            `json:"state"`
	Zone      string            `json:"zone,omitempty"`  // the domain at the company
	Wrote     map[string]string `json:"wrote,omitempty"` // our records: name and address
	Proof     []string          `json:"proof,omitempty"` // proof records that can still be there
	RecordIDs map[string]string `json:"recordIDs,omitempty"`
	approval  string            // one attempt, never persisted
	Tries     int               `json:"tries,omitempty"` // that failed, one after the other
}

var (
	ErrDomain = errors.New("this is not a full name")
	ErrToken  = errors.New("this is not a token")
	ErrReach  = errors.New("the server does not have this network")
	ErrNone   = errors.New("there is no address")
)

const (
	atHome  = "home"
	private = "private"
	done    = "done"

	settingFile = "setting.json"
	accountFile = "account.pem"
	certFile    = "address.pem" // the key and the certificate in one file, so they always fit

	firstWait = time.Hour
	longWait  = 24 * time.Hour
	mostWait  = 8 * longWait // the certificate company can say "in a week"
	leaveTime = 15 * time.Second
)

// New reads what the gate saved before.
func New(cfg Config) *Address {
	if cfg.Directory == "" {
		cfg.Directory = acme.LetsEncryptURL
	}
	if cfg.Company == nil {
		cfg.Company = http.DefaultTransport
	}
	if cfg.Issuer == nil {
		cfg.Issuer = http.DefaultTransport
	}
	if cfg.Servers == nil {
		cfg.Servers = nameServers
	}
	if cfg.Own == nil {
		cfg.Own = func() Own { return ownNow(cfg.Home) }
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	for d, normal := range map[*time.Duration]time.Duration{&cfg.Look: time.Minute, &cfg.Ask: 2 * time.Second, &cfg.Patience: 5 * time.Minute} {
		if *d == 0 {
			*d = normal
		}
	}
	// A power cut can leave a file that has no name yet, and it can have the token.
	half, _ := filepath.Glob(filepath.Join(cfg.Dir, file.Half))
	for _, path := range half {
		os.Remove(path)
	}
	a := &Address{cfg: cfg, wake: make(chan struct{}, 1)}
	b, err := os.ReadFile(a.path(settingFile))
	if err == nil {
		err = json.Unmarshal(b, &a.memory)
	}
	if err != nil {
		a.memory = memory{}
		if !errors.Is(err, os.ErrNotExist) {
			slog.Error("the saved safe address is not good, it has to be set again", "error", err)
		}
	}
	if a.memory.Domain != "" {
		a.cert = a.savedCert(a.memory)
	}
	return a
}

func (a *Address) path(name string) string { return filepath.Join(a.cfg.Dir, name) }

/* ---------- What the owner does ---------- */

// Set begins with a new setting. Run does the work, and Status says how it goes.
func (a *Address) Set(ctx context.Context, s Setting) error {
	var ok bool
	if s.Domain, ok = clean(s.Domain); !ok {
		return ErrDomain
	}
	if s.Token = strings.TrimSpace(s.Token); s.Token == "" || len(s.Token) > 500 || strings.ContainsFunc(s.Token, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return ErrToken
	}
	if own := a.cfg.Own(); s.Reach != atHome && (s.Reach != private || !own.Private.IsValid()) {
		return ErrReach
	}
	a.mu.Lock()
	old := a.memory
	a.mu.Unlock()
	m := memory{Setting: s, State: Status{Step: "token"}}
	if old.Domain == s.Domain {
		m.Wrote, m.Proof, m.RecordIDs = old.Wrote, old.Proof, old.RecordIDs
	}
	a.begin(m)
	err := a.save()
	if old.Domain != s.Domain {
		a.leave(ctx, old)
	}
	return err
}

// begin stops the work of this moment and starts with m.
func (a *Address) begin(m memory) {
	a.mu.Lock()
	a.memory = m
	a.number++
	a.cert = nil
	if m.Domain != "" {
		a.cert = a.savedCert(m)
	}
	if a.cancel != nil {
		a.cancel()
	}
	a.mu.Unlock()
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

// Again tries now. Approval applies only to the exact records the owner saw.
func (a *Address) Again(_ context.Context, take string) error {
	a.mu.Lock()
	m := a.memory
	a.mu.Unlock()
	if m.Domain == "" {
		return ErrNone
	}
	if take != "" && take != m.State.Revision {
		return ErrDomain
	}
	m.approval = take
	m.State.Revision, m.State.Conflicts = "", nil
	m.State.Problem, m.State.Next, m.State.To, m.State.Detail = "", time.Time{}, "", ""
	a.begin(m)
	return a.save()
}

// Stop ends the address and forgets the token. left has the names that are still
// at the company, because nobody could delete them.
func (a *Address) Stop(ctx context.Context) (left []string, err error) {
	a.mu.Lock()
	old := a.memory
	a.mu.Unlock()
	a.begin(memory{})
	if err := a.save(); err != nil {
		return nil, err
	}
	return a.leave(ctx, old), nil
}

// Status says how it goes.
func (a *Address) Status() Status {
	own := a.cfg.Own()
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.memory.State
	s.Domain, s.Reach = a.memory.Domain, a.memory.Reach
	s.Private = own.Private.IsValid()
	if s.Private {
		s.Network = own.Network
	}
	if a.cert != nil {
		s.Until = a.cert.Leaf.NotAfter
	}
	return s
}

// Certificate gives the certificate for a name, or nil if the gate has to use its
// own one.
func (a *Address) Certificate(name string) *tls.Certificate {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cert == nil || name == "" || a.cert.Leaf.VerifyHostname(name) != nil || !a.cfg.Now().Before(a.cert.Leaf.NotAfter) {
		return nil
	}
	return a.cert.Certificate
}

/* ---------- The work ---------- */

// Run works until ctx ends. Without an address it sleeps.
func (a *Address) Run(ctx context.Context) {
	for ctx.Err() == nil {
		a.mu.Lock()
		m, number := a.memory, a.number
		work, cancel := context.WithCancel(ctx)
		a.cancel = cancel
		a.mu.Unlock()

		var look <-chan time.Time
		if m.Domain != "" {
			a.turn(work, &job{Address: a, memory: m, number: number})
			look = time.After(a.cfg.Look)
		}
		cancel()
		select {
		case <-ctx.Done():
		case <-a.wake:
			a.follow.tries, a.follow.next = 0, time.Time{}
		case <-look:
		}
	}
}

// job is the work for one setting. It has its own copy of the memory.
type job struct {
	*Address
	memory
	number int
}

// keep saves what the job knows now. It fails if the owner changed the setting.
func (j *job) keep() error {
	j.mu.Lock()
	if j.number != j.Address.number {
		j.mu.Unlock()
		return context.Canceled
	}
	j.Address.memory = j.memory
	j.Address.memory.Wrote = maps.Clone(j.memory.Wrote)
	j.Address.memory.RecordIDs = maps.Clone(j.memory.RecordIDs)
	j.Address.memory.approval = ""
	j.mu.Unlock()
	return j.save()
}

func (a *Address) save() error {
	a.saving.Lock()
	defer a.saving.Unlock()
	a.mu.Lock()
	m := a.memory
	b, err := json.Marshal(m)
	a.mu.Unlock()
	if err != nil {
		return err
	}
	if m.Domain == "" {
		if err := os.Remove(a.path(settingFile)); !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	return file.Save(a.path(settingFile), b)
}

// turn does what is necessary now.
func (a *Address) turn(ctx context.Context, j *job) {
	now := a.cfg.Now()
	if j.State.Step != done {
		if j.State.Problem != "" && (j.State.Next.IsZero() || early(now, j.State.Next)) {
			return // the owner has to do something, or it is too early
		}
		if err := j.setUp(ctx); err != nil {
			j.failed(ctx, err)
			return
		}
	}
	j.stay(ctx)
	if early(now, j.State.Next) || !j.needsCert() {
		return
	}
	if err := j.renew(ctx); err != nil {
		j.failed(ctx, err)
	}
}

// early says that we have to wait. If the time is too far away, the clock of the
// server was wrong when we wrote it.
func early(now, next time.Time) bool { return now.Before(next) && next.Sub(now) < mostWait }

func (j *job) needsCert() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.cert == nil || j.cert.from != j.cfg.Directory || !j.cfg.Now().Before(renewAt(j.cert.Certificate))
}

// renewAt is when one third of the life is left.
func renewAt(c *tls.Certificate) time.Time {
	return c.Leaf.NotAfter.Add(-c.Leaf.NotAfter.Sub(c.Leaf.NotBefore) / 3)
}

func (j *job) step(name string) error {
	j.State.Step, j.State.Problem, j.State.Next = name, "", time.Time{}
	return j.keep()
}

// setUp does all steps one time.
func (j *job) setUp(ctx context.Context) error {
	if err := j.step("token"); err != nil {
		return err
	}
	c := j.company()
	zone, err := c.zoneOf(ctx, j.Domain)
	if err != nil {
		return err
	}
	j.Zone = zone
	if err := j.step("name"); err != nil {
		return err
	}
	if err := j.point(ctx, c); err != nil {
		return err
	}
	j.approval = ""
	if err := j.step("seen"); err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(j.Wrote)) {
		err := j.waitFor(ctx, j.cfg.Patience/5, name, []string{j.Wrote[name]}, lookAddress)
		if ctx.Err() != nil {
			return ctx.Err()
		} else if err != nil {
			// The company took the record. But some routers answer all questions of the
			// house, and hide the addresses of a home network. The proof has no address.
			slog.Warn("nobody shows the new name to this server, I go on", "name", name, "error", err)
			break
		}
	}
	if err := j.step("proof"); err != nil {
		return err
	}
	if j.needsCert() {
		if err := j.prove(ctx); err != nil {
			return err
		}
	}
	j.Tries = 0
	return j.step(done)
}

// renew gets the next certificate. The old one stays in use until then.
func (j *job) renew(ctx context.Context) error {
	if err := j.prove(ctx); err != nil {
		return err
	}
	j.Tries = 0
	return j.step(done)
}

// failed keeps the reason, and the time of the next try.
func (j *job) failed(ctx context.Context, err error) {
	if ctx.Err() != nil {
		return // the owner changed the setting, or the gate ends
	}
	p := problemOf(err)
	j.State.Problem, j.State.To, j.State.Detail = p.name, p.to, p.detail
	j.State.Next = time.Time{}
	if !p.owner || j.State.Step == done {
		j.Tries++
		wait := longWait
		if j.Tries < 6 {
			wait = min(longWait, firstWait<<(j.Tries-1))
		}
		j.State.Next = j.cfg.Now().Add(max(wait, p.wait))
	}
	slog.Warn("the safe address", "step", j.State.Step, "problem", p.name, "error", err, "next", j.State.Next)
	if err := j.keep(); err != nil && !errors.Is(err, context.Canceled) {
		slog.Error("the state of the safe address is not saved", "error", err)
	}
}

// stay keeps a finished address at this server when the server gets another
// address. Most routers do this after they start, and then the internet can be
// away for some minutes. So the first tries come soon.
func (j *job) stay(ctx context.Context) {
	own, old := j.cfg.Own(), j.State
	lost := ""
	if j.Reach == private && !own.Private.IsValid() {
		lost = "network"
	} else if own.Network != "" {
		j.State.Network = own.Network // for the day when it is off
	}
	if now := j.cfg.Now(); j.changed(own) {
		if early(now, j.follow.next) {
			lost = old.Lost
		} else if err := j.point(ctx, j.company()); ctx.Err() != nil {
			return
		} else if err != nil {
			p := problemOf(err)
			lost, j.State.To = p.name, p.to
			j.follow.tries++
			j.follow.next = now.Add(min(time.Hour, time.Minute<<min(j.follow.tries-1, 6)))
			if lost != old.Lost {
				slog.Warn("the safe address does not lead here", "problem", p.name, "error", err)
			}
		} else {
			j.follow.tries, j.State.To = 0, ""
			old.Lost = "changed" // so that it is saved
		}
	}
	if j.State.Lost = lost; lost != old.Lost || j.State.Network != old.Network || j.State.Revision != old.Revision {
		if err := j.keep(); err != nil && !errors.Is(err, context.Canceled) {
			slog.Error("the state of the safe address is not saved", "error", err)
		}
	}
}

// want gives the address for each of our names.
func (m *memory) want(own Own) map[string]string {
	all := map[string]string{}
	to := own.Home
	if m.Reach == private {
		to = own.Private
	}
	if to.IsValid() {
		all[m.Domain] = to.String()
	}
	if own.Home.IsValid() {
		all["home."+m.Domain] = own.Home.String()
	}
	return all
}

func (j *job) changed(own Own) bool {
	for name, to := range j.want(own) {
		if j.Wrote[name] != to {
			return true
		}
	}
	return false
}

// point writes our records. Both names are checked before the first one changes.
func (j *job) point(ctx context.Context, c *company) error {
	own := j.cfg.Own()
	want := j.want(own)
	if own.Network != "" {
		j.State.Network = own.Network
	}
	if len(want) == 0 {
		return &problem{name: "no_internet", err: errors.New("the server has no address")}
	}
	there := map[string][]found{}
	names := slices.Sorted(maps.Keys(want))
	var conflicts []string
	var versions []recordInfo
	first := ""
	for _, name := range names {
		records, err := c.at(ctx, j.Zone, name)
		if err != nil {
			return err
		}
		slices.SortFunc(records, func(a, b found) int { return strings.Compare(a.info.ID, b.info.ID) })
		there[name] = records
		for _, r := range records {
			if j.owns(name, r) {
				continue
			}
			if first == "" {
				first = r.to
			}
			conflicts = append(conflicts, name+" "+r.info.Type+" "+r.to)
			versions = append(versions, r.info)
		}
	}
	// No mutation until both names match the exact approval, including any
	// replacement with the same IP. A retry checks everything again.
	j.State.Revision, j.State.Conflicts = "", nil
	if len(versions) > 0 {
		snapshot, err := json.Marshal([]any{j.Zone, want, versions})
		if err != nil {
			return err
		}
		revision := fmt.Sprintf("%x", sha256.Sum256(snapshot))
		if j.approval != revision {
			j.State.Revision, j.State.Conflicts = revision, conflicts
			return &problem{name: "name_taken", to: first, owner: true}
		}
	}
	j.approval = ""
	j.Wrote = maps.Clone(j.Wrote)
	j.RecordIDs = maps.Clone(j.RecordIDs)
	if j.Wrote == nil {
		j.Wrote = map[string]string{}
	}
	if j.RecordIDs == nil {
		j.RecordIDs = map[string]string{}
	}
	for _, name := range names {
		id, err := c.write(ctx, j.Zone, name, want[name], j.Wrote[name], there[name])
		if err != nil {
			return err
		}
		j.Wrote[name], j.RecordIDs[name] = want[name], id
		if err := j.keep(); err != nil {
			return err
		}
	}
	return nil
}

func (m *memory) owns(name string, r found) bool {
	return r.info.Type == "A" && !r.info.Proxied && r.to == m.Wrote[name] && r.info.ID != "" && r.info.ID == m.RecordIDs[name]
}

// leave deletes our records, and gives the names where this did not work.
func (a *Address) leave(ctx context.Context, m memory) (left []string) {
	if len(m.Wrote) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, leaveTime)
	defer cancel()
	c := newCompany(a.cfg.Company, m.Token)
	for _, name := range slices.Sorted(maps.Keys(m.Wrote)) {
		records, err := c.at(ctx, m.Zone, name)
		for _, r := range records {
			if err == nil && m.owns(name, r) {
				err = c.remove(ctx, m.Zone, r)
			}
		}
		if err != nil {
			slog.Warn("a record of the old safe address is still there", "name", name, "error", err)
			left = append(left, name)
		}
	}
	return left
}

/* ---------- Names and addresses ---------- */

var label = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// clean gives the name as we use it. People copy it from a browser, so https://
// and a / at the end are good.
func clean(name string) (string, bool) {
	name = strings.ToLower(strings.TrimSpace(name))
	name = strings.TrimPrefix(strings.TrimPrefix(name, "https://"), "http://")
	name = strings.TrimSuffix(strings.TrimSuffix(name, "/"), ".")
	parts := strings.Split(name, ".")
	if len(parts) < 2 || len(name) > 230 || !slices.ContainsFunc([]rune(parts[len(parts)-1]), func(r rune) bool { return r >= 'a' }) {
		return "", false
	}
	for _, p := range parts {
		if !label.MatchString(p) {
			return "", false
		}
	}
	return name, true
}

// ownNow finds the addresses of this server. fixed is for a server behind another
// router.
func ownNow(fixed netip.Addr) (own Own) {
	own.Private, own.Network = home.Private()
	if own.Home = fixed; fixed.IsValid() {
		return own
	}
	all, _ := home.Addresses()
	if i := slices.IndexFunc(all, func(a netip.Addr) bool { return a.Is4() && a != own.Private }); i >= 0 {
		own.Home = all[i]
	}
	return own
}

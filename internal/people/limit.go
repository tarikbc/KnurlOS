package people

import (
	"net/netip"
	"sync"
	"time"
)

// Limiter makes an address wait after wrong passwords. It lives in memory only.
type Limiter struct {
	Now func() time.Time

	mu    sync.Mutex
	tries map[netip.Prefix]try
}

type try struct {
	wrong      int
	last, next time.Time
}

const (
	freeTries    = 5
	forgetTries  = time.Hour
	addressesMax = 1024
)

var waits = []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 15 * time.Minute}

func NewLimiter() *Limiter {
	return &Limiter{Now: time.Now, tries: map[netip.Prefix]try{}}
}

// key is the address, or for IPv6 its network: one device has many addresses there.
func key(a netip.Addr) netip.Prefix {
	a = a.Unmap().WithZone("")
	bits := 32
	if a.Is6() {
		bits = 64
	}
	p, _ := a.Prefix(bits)
	return p
}

// Take asks for one try. The answer 0 means: try now. This try counts as wrong
// until Right says something else, so many tries at the same moment do not get
// more than one after the other. Any other answer is the time to wait.
func (l *Limiter) Take(a netip.Addr) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	k, now := key(a), l.Now()
	t := l.tries[k]
	if now.Sub(t.last) >= forgetTries {
		t = try{}
	}
	if w := t.next.Sub(now); w > 0 {
		return w
	}
	t.wrong++
	t.last = now
	if n := t.wrong - freeTries; n >= 0 {
		t.next = now.Add(waits[min(n, len(waits)-1)])
	}
	if _, known := l.tries[k]; !known && len(l.tries) >= addressesMax && !l.dropOldest(now) {
		return waits[0]
	}
	l.tries[k] = t
	return 0
}

// Right gives one try back, because it was correct. The wrong tries before it
// stay: else a person with an account gets free tries for the account of
// somebody else.
func (l *Limiter) Right(a netip.Addr) {
	l.mu.Lock()
	defer l.mu.Unlock()
	k := key(a)
	t := l.tries[k]
	if t.wrong <= 1 {
		delete(l.tries, k)
		return
	}
	t.wrong--
	t.next = time.Time{}
	l.tries[k] = t
}

// dropOldest makes one place free, but never the place of an address that must
// wait now. It says if there was one.
func (l *Limiter) dropOldest(now time.Time) bool {
	var oldest netip.Prefix
	for k, t := range l.tries {
		if !t.next.After(now) && (!oldest.IsValid() || t.last.Before(l.tries[oldest].last)) {
			oldest = k
		}
	}
	delete(l.tries, oldest)
	return oldest.IsValid()
}

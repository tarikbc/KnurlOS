package people

import (
	"context"
	"database/sql"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// clock is a time that a test can move.
type clock struct{ now time.Time }

func (c *clock) Now() time.Time          { return c.now }
func (c *clock) forward(d time.Duration) { c.now = c.now.Add(d) }

func newStore(t *testing.T) (*Store, *clock) {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	c := &clock{time.Date(2027, 1, 5, 12, 0, 0, 0, time.UTC)}
	s.Now = c.Now
	return s, c
}

func addOwner(t *testing.T, s *Store, name, password string) Person {
	t.Helper()
	p, err := s.add(t.Context(), s.db, Owner, name, password)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// countArgon counts how many times a password is calculated.
func countArgon(t *testing.T) *atomic.Int64 {
	t.Helper()
	n, real := new(atomic.Int64), idKey
	idKey = func(p, salt []byte, time, memory uint32, threads uint8, size uint32) []byte {
		n.Add(1)
		return real(p, salt, time, memory, threads, size)
	}
	t.Cleanup(func() { idKey = real })
	return n
}

func seen(t *testing.T, s *Store) int64 {
	t.Helper()
	var v int64
	if err := s.db.QueryRow("SELECT seen FROM session").Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestSignInRightAndWrong(t *testing.T) {
	t.Parallel()
	s, _ := newStore(t)
	want := addOwner(t, s, "João", "correct horse")
	got, err := s.SignIn(t.Context(), "João", "correct horse")
	if err != nil || got != want || got.Role != "owner" || got.Name != "João" {
		t.Fatalf("got %+v, %v", got, err)
	}
	for _, try := range [][2]string{{"João", "wrong horse"}, {"Maria", "correct horse"}, {"", ""}} {
		if p, err := s.SignIn(t.Context(), try[0], try[1]); !errors.Is(err, ErrWrongSignIn) || p != (Person{}) {
			t.Errorf("%q: got %+v, %v", try, p, err)
		}
	}
}

func TestUnknownNameTakesAsLong(t *testing.T) {
	s, _ := newStore(t)
	addOwner(t, s, "João", "correct horse")
	n := countArgon(t)
	s.SignIn(t.Context(), "João", "wrong horse")
	known := n.Swap(0)
	s.SignIn(t.Context(), "Maria", "wrong horse")
	if unknown := n.Load(); known != 1 || unknown != 1 {
		t.Fatalf("known name: %d calculations, unknown name: %d", known, unknown)
	}
}

func TestNameIsForgiving(t *testing.T) {
	t.Parallel()
	s, _ := newStore(t)
	p := addOwner(t, s, " João  Silva", "correct horse")
	if p.Name != "João Silva" {
		t.Fatalf("saved as %q", p.Name)
	}
	if _, err := s.SignIn(t.Context(), " joão silva ", "correct horse"); err != nil {
		t.Fatal(err)
	}
}

func TestPasswordSpacesCount(t *testing.T) {
	t.Parallel()
	s, _ := newStore(t)
	addOwner(t, s, "João", "correct horse ")
	if _, err := s.SignIn(t.Context(), "João", "correct horse"); !errors.Is(err, ErrWrongSignIn) {
		t.Fatalf("without the space: %v", err)
	}
	if _, err := s.SignIn(t.Context(), "João", "correct horse "); err != nil {
		t.Fatal(err)
	}
}

func TestNameAndPasswordLimits(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, password string
		want           error
	}{
		{"João", "1234567", ErrPasswordShort},
		{"João", "ñandúñan", nil}, // 8 characters, 11 bytes
		{"João", strings.Repeat("a", 1024), nil},
		{"João", strings.Repeat("a", 1025), ErrPasswordLong},
		{"", "12345678", ErrNameMissing},
		{" \t\n ", "12345678", ErrNameMissing},
		{strings.Repeat("ã", 60), "12345678", nil},
		{strings.Repeat("ã", 61), "12345678", ErrNameLong},
	} {
		s, _ := newStore(t)
		if _, err := s.add(t.Context(), s.db, Owner, c.name, c.password); !errors.Is(err, c.want) {
			t.Errorf("name %.10q, password %.10q: got %v, want %v", c.name, c.password, err, c.want)
		}
	}
}

func TestHasOwner(t *testing.T) {
	t.Parallel()
	s, _ := newStore(t)
	if has, err := s.HasOwner(t.Context()); err != nil || has {
		t.Fatalf("empty: %v, %v", has, err)
	}
	addOwner(t, s, "João", "correct horse")
	if has, err := s.HasOwner(t.Context()); err != nil || !has {
		t.Fatalf("with owner: %v, %v", has, err)
	}
}

func TestFileIsPrivate(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "panel.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	addOwner(t, s, "João", "correct horse")
	files, _ := filepath.Glob(path + "*")
	if len(files) < 2 {
		t.Fatalf("only %v", files)
	}
	for _, f := range files {
		if i, err := os.Stat(f); err != nil || i.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v, %v", filepath.Base(f), i.Mode(), err)
		}
	}
}

func TestTokenIsNotInTheFile(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "panel.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	p := addOwner(t, s, "João", "correct horse")
	token, err := s.NewSession(t.Context(), p.ID, "iPhone")
	if err != nil || len(token) != 43 {
		t.Fatalf("token %q, %v", token, err)
	}
	for _, closed := range []bool{false, true} {
		if closed {
			s.Close()
		}
		files, _ := filepath.Glob(path + "*")
		var all string
		for _, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			all += string(b)
		}
		if !strings.Contains(all, "iPhone") {
			t.Fatal("the test does not see the session in the file")
		}
		if strings.Contains(all, token) || strings.Contains(all, "correct horse") {
			t.Fatal("a secret is in the file")
		}
	}
}

func TestSessionEndsAfter30Days(t *testing.T) {
	t.Parallel()
	s, c := newStore(t)
	p := addOwner(t, s, "João", "correct horse")
	token, _ := s.NewSession(t.Context(), p.ID, "Mac")
	for range 2 { // the second time proves that the first use made it longer
		c.forward(29*24*time.Hour + 23*time.Hour)
		if got, err := s.SessionPerson(t.Context(), token); err != nil || got != p {
			t.Fatalf("got %+v, %v", got, err)
		}
	}
	c.forward(30 * 24 * time.Hour)
	if _, err := s.SessionPerson(t.Context(), token); !errors.Is(err, ErrNoSession) {
		t.Fatalf("after 30 days: %v", err)
	}
}

func TestSessionOfAnotherToken(t *testing.T) {
	t.Parallel()
	s, _ := newStore(t)
	p := addOwner(t, s, "João", "correct horse")
	a, _ := s.NewSession(t.Context(), p.ID, "Mac")
	b, _ := s.NewSession(t.Context(), p.ID, "iPhone")
	if a == b {
		t.Fatal("two sessions with one token")
	}
	for _, bad := range []string{"", "x", a[:42], a + "A"} {
		if _, err := s.SessionPerson(t.Context(), bad); !errors.Is(err, ErrNoSession) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if err := s.EndSession(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SessionPerson(t.Context(), a); !errors.Is(err, ErrNoSession) {
		t.Fatalf("ended session: %v", err)
	}
	if _, err := s.SessionPerson(t.Context(), b); err != nil {
		t.Fatalf("the other session: %v", err)
	}
}

func TestOldSessionsLeaveTheFile(t *testing.T) {
	t.Parallel()
	s, c := newStore(t)
	p := addOwner(t, s, "João", "correct horse")
	s.NewSession(t.Context(), p.ID, "old")
	c.forward(31 * 24 * time.Hour)
	s.NewSession(t.Context(), p.ID, "new")
	var n int
	if s.db.QueryRow("SELECT count(*) FROM session").Scan(&n); n != 1 {
		t.Fatalf("%d sessions in the file", n)
	}
}

func TestSeenIsWrittenOncePerHour(t *testing.T) {
	t.Parallel()
	s, c := newStore(t)
	p := addOwner(t, s, "João", "correct horse")
	token, _ := s.NewSession(t.Context(), p.ID, "Mac")
	first, begin := seen(t, s), c.now
	for i := range 100 {
		c.now = begin.Add(time.Duration(i) * 59 * time.Minute / 99)
		if _, err := s.SessionPerson(t.Context(), token); err != nil {
			t.Fatal(err)
		}
	}
	if got := seen(t, s); got != first {
		t.Fatalf("written in the first 59 minutes: %d, %d", first, got)
	}
	c.now = begin.Add(61 * time.Minute)
	s.SessionPerson(t.Context(), token)
	if got := seen(t, s); got != first+61*60 {
		t.Fatalf("after 61 minutes: %d, want %d", got, first+61*60)
	}
}

func TestClockGoesBack(t *testing.T) {
	t.Parallel()
	s, c := newStore(t)
	p := addOwner(t, s, "João", "correct horse")
	token, _ := s.NewSession(t.Context(), p.ID, "Mac")
	c.forward(-10 * 365 * 24 * time.Hour)
	if _, err := s.SessionPerson(t.Context(), token); err != nil {
		t.Fatal(err)
	}
	// The end counts from the corrected clock, not from the wrong one.
	c.forward(31 * 24 * time.Hour)
	if _, err := s.SessionPerson(t.Context(), token); !errors.Is(err, ErrNoSession) {
		t.Fatalf("31 days later: %v", err)
	}
}

func TestOldFileIsMigrated(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "panel.db")
	empty, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := empty.Exec("PRAGMA user_version = 0; VACUUM"); err != nil {
		t.Fatal(err)
	}
	empty.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	addOwner(t, s, "João", "correct horse")
	s.Close()
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.SignIn(t.Context(), "João", "correct horse"); err != nil {
		t.Fatal(err)
	}
}

func TestSignInStopsWhenTheVisitorLeaves(t *testing.T) {
	t.Parallel()
	s, _ := newStore(t)
	addOwner(t, s, "João", "correct horse")
	for range cap(s.work) { // both places are taken
		s.work <- struct{}{}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err := s.SignIn(ctx, "João", "correct horse"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v", err)
	}
}

func newLimiter() (*Limiter, *clock) {
	l, c := NewLimiter(), &clock{time.Date(2027, 1, 5, 12, 0, 0, 0, time.UTC)}
	l.Now = c.Now
	return l, c
}

func TestLimiter(t *testing.T) {
	t.Parallel()
	l, c := newLimiter()
	a, b := netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("192.0.2.2")
	for i := range 5 {
		if w := l.Take(a); w != 0 {
			t.Fatalf("try %d: wait %v", i+1, w)
		}
	}
	for i, want := range []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 15 * time.Minute, 15 * time.Minute} {
		if w := l.Take(a); w != want {
			t.Fatalf("round %d: wait %v, want %v", i, w, want)
		}
		if w := l.Take(b); w != 0 && i == 0 {
			t.Fatalf("another address waits %v", w)
		}
		c.forward(want - time.Second)
		if w := l.Take(a); w != time.Second {
			t.Fatalf("round %d: one second before the end: %v", i, w)
		}
		c.forward(time.Second)
		if w := l.Take(a); w != 0 {
			t.Fatalf("round %d: after the wait: %v", i, w)
		}
	}
	l.Right(a)
	if w := l.Take(a); w != 0 {
		t.Fatalf("after a correct try: %v", w)
	}
}

func TestLimiterForgetsAfterAnHour(t *testing.T) {
	t.Parallel()
	l, c := newLimiter()
	a := netip.MustParseAddr("192.0.2.1")
	for range 4 {
		l.Take(a)
	}
	c.forward(time.Hour)
	for i := range 5 {
		if w := l.Take(a); w != 0 {
			t.Fatalf("try %d after an hour: %v", i+1, w)
		}
	}
	if w := l.Take(a); w != 30*time.Second {
		t.Fatalf("got %v", w)
	}
}

func TestLimiterIPv6(t *testing.T) {
	t.Parallel()
	l, _ := newLimiter()
	for _, a := range []string{"fd00::1", "fd00::2", "fd00::3", "fd00::1%eth0", "fd00::ffff:1"} {
		l.Take(netip.MustParseAddr(a))
	}
	if w := l.Take(netip.MustParseAddr("fd00::9")); w != 30*time.Second {
		t.Fatalf("same /64: %v", w)
	}
	if w := l.Take(netip.MustParseAddr("fd00:0:0:1::9")); w != 0 {
		t.Fatalf("another /64: %v", w)
	}
	for range 5 {
		l.Take(netip.MustParseAddr("::ffff:192.0.2.1"))
	}
	if w := l.Take(netip.MustParseAddr("192.0.2.1")); w != 30*time.Second {
		t.Fatalf("the same IPv4 address in its other form: %v", w)
	}
}

func TestLimiterIsBounded(t *testing.T) {
	t.Parallel()
	l, c := newLimiter()
	first := netip.MustParseAddr("10.0.0.0")
	a := first
	for range 5000 {
		l.Take(a)
		a = a.Next()
		c.forward(time.Millisecond)
	}
	if n := len(l.tries); n > 1024 {
		t.Fatalf("%d addresses kept", n)
	}
	if _, ok := l.tries[key(a.Prev())]; !ok {
		t.Fatal("the newest address is gone")
	}
	if _, ok := l.tries[key(first)]; ok {
		t.Fatal("the oldest address is still there")
	}
}

// Many tries at the same time must not get more than five comparisons.
func TestLimiterManyAtOnce(t *testing.T) {
	t.Parallel()
	l, _ := newLimiter()
	a := netip.MustParseAddr("192.0.2.1")
	var free atomic.Int64
	done := make(chan bool)
	for range 200 {
		go func() {
			if l.Take(a) == 0 {
				free.Add(1)
			}
			done <- true
		}()
	}
	for range 200 {
		<-done
	}
	if free.Load() != 5 {
		t.Fatalf("%d tries were free", free.Load())
	}
}

// Somebody with an account must not get free tries for another account.
func TestOwnSignInDoesNotForgetWrongTries(t *testing.T) {
	t.Parallel()
	l, c := newLimiter()
	a := netip.MustParseAddr("192.0.2.1")
	for range 4 {
		l.Take(a) // wrong
	}
	l.Take(a)
	l.Right(a) // the own account
	if w := l.Take(a); w != 0 {
		t.Fatalf("the fifth wrong try waits %v", w)
	}
	if w := l.Take(a); w != 30*time.Second {
		t.Fatalf("after five wrong tries: %v", w)
	}
	c.forward(30 * time.Second)
	l.Take(a)
	l.Right(a)
	l.Take(a) // wrong, the sixth
	if w := l.Take(a); w != time.Minute {
		t.Fatalf("after six wrong tries: %v", w)
	}
}

func TestLimiterKeepsWhoMustWait(t *testing.T) {
	t.Parallel()
	l, c := newLimiter()
	bad := netip.MustParseAddr("192.0.2.1")
	for range 5 {
		l.Take(bad)
	}
	a := netip.MustParseAddr("10.0.0.0")
	for range 3000 {
		l.Take(a)
		a = a.Next()
		c.forward(time.Millisecond)
	}
	if w := l.Take(bad); w <= 0 {
		t.Fatal("other addresses pushed it out of the list")
	}
}

func TestLimiterFullOfWaiting(t *testing.T) {
	t.Parallel()
	l, c := newLimiter()
	a := netip.MustParseAddr("10.0.0.0")
	for range 1024 {
		for range 5 {
			l.Take(a)
		}
		a = a.Next()
	}
	if w := l.Take(a); w != 30*time.Second {
		t.Fatalf("a new address with a full list: %v", w)
	}
	c.forward(30 * time.Second)
	if w := l.Take(a); w != 0 {
		t.Fatalf("30 seconds later: %v", w)
	}
}

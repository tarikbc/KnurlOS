package people

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

func newCode(t *testing.T, s *Store) string {
	t.Helper()
	code, err := s.NewCode(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return code
}

// wrongCode is well formed, but not the code.
func wrongCode(code string) string {
	if strings.HasPrefix(code, "A") {
		return "B" + code[1:]
	}
	return "A" + code[1:]
}

func triesLeft(t *testing.T, s *Store) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow("SELECT tries FROM code").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestNewCodeIsReadable(t *testing.T) {
	t.Parallel()
	s, _ := newStore(t)
	form := regexp.MustCompile(`^[A-HJKMNP-Z2-9]{3}-[A-HJKMNP-Z2-9]{3}$`) // no I, L, O, 0 or 1
	used := map[string]bool{}
	for range 30 {
		code := newCode(t, s)
		if !form.MatchString(code) || used[code] {
			t.Fatalf("code %q", code)
		}
		used[code] = true
	}
}

func TestCodeForms(t *testing.T) {
	t.Parallel()
	s, _ := newStore(t)
	code := newCode(t, s)
	a, b := code[:3], code[4:]
	for _, typed := range []string{code, a + b, strings.ToLower(a + b), a + " " + b, " " + strings.ToLower(code) + "\n", a + "–" + b} {
		if err := s.CheckCode(t.Context(), typed); err != nil {
			t.Errorf("%q for %q: %v", typed, code, err)
		}
	}
}

func TestTenWrongTries(t *testing.T) {
	t.Parallel()
	s, _ := newStore(t)
	code := newCode(t, s)
	for want := 9; want >= 0; want-- {
		var wrong *CodeError
		if err := s.CheckCode(t.Context(), wrongCode(code)); !errors.As(err, &wrong) || wrong.Left != want {
			t.Fatalf("want %d left, got %v", want, err)
		}
	}
	for _, c := range []string{wrongCode(code), code} {
		if err := s.CheckCode(t.Context(), c); !errors.Is(err, ErrCodeDead) {
			t.Fatalf("after ten tries: %v", err)
		}
	}
	if err := s.CheckCode(t.Context(), newCode(t, s)); err != nil {
		t.Fatalf("a new code: %v", err)
	}
}

func TestManyWrongTriesAtOnce(t *testing.T) {
	s, _ := newStore(t)
	wrong := wrongCode(newCode(t, s))
	n := countArgon(t)
	var all sync.WaitGroup
	for range 200 {
		all.Go(func() { s.CheckCode(t.Context(), wrong) })
	}
	all.Wait()
	if n.Load() != 10 {
		t.Fatalf("%d comparisons", n.Load())
	}
}

func TestRightCheckCostsNothing(t *testing.T) {
	t.Parallel()
	s, _ := newStore(t)
	code := newCode(t, s)
	for range 50 {
		if err := s.CheckCode(t.Context(), code); err != nil {
			t.Fatal(err)
		}
	}
	if n := triesLeft(t, s); n != 10 {
		t.Fatalf("%d tries left", n)
	}
}

func TestNoCode(t *testing.T) {
	t.Parallel()
	s, _ := newStore(t)
	if err := s.CheckCode(t.Context(), "ABC-DEF"); !errors.Is(err, ErrCodeDead) {
		t.Fatal(err)
	}
}

func TestCreateOwner(t *testing.T) {
	t.Parallel()
	s, _ := newStore(t)
	code := newCode(t, s)
	p, err := s.CreateOwner(t.Context(), code, " João ", "correct horse")
	if err != nil || p.Name != "joão" || p.Role != Owner {
		t.Fatalf("%+v, %v", p, err)
	}
	if got, err := s.SignIn(t.Context(), "joão", "correct horse"); err != nil || got != p {
		t.Fatalf("%+v, %v", got, err)
	}
	if err := s.CheckCode(t.Context(), code); !errors.Is(err, ErrOwnerExists) {
		t.Fatalf("check after the setup: %v", err)
	}
	if _, err := s.CreateOwner(t.Context(), code, "Maria", "correct horse"); !errors.Is(err, ErrOwnerExists) {
		t.Fatalf("a second owner: %v", err)
	}
}

func TestCodeWorksOnce(t *testing.T) {
	t.Parallel()
	s, _ := newStore(t)
	code := newCode(t, s)
	if _, err := s.CreateOwner(t.Context(), code, "João", "correct horse"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResetOwner(t.Context(), code, "new password"); !errors.Is(err, ErrCodeDead) {
		t.Fatalf("the setup code opens the account again: %v", err)
	}
	code = newCode(t, s)
	if _, err := s.ResetOwner(t.Context(), code, "new password"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResetOwner(t.Context(), code, "third password"); !errors.Is(err, ErrCodeDead) {
		t.Fatalf("a used code: %v", err)
	}
}

func TestTwoOwnersAtOnce(t *testing.T) {
	t.Parallel()
	s, _ := newStore(t)
	code := newCode(t, s)
	errs := make([]error, 20)
	var all sync.WaitGroup
	for i := range errs {
		all.Go(func() { _, errs[i] = s.CreateOwner(t.Context(), code, "João", "correct horse") })
	}
	all.Wait()
	made := 0
	for _, err := range errs {
		if err == nil {
			made++
		} else if !errors.Is(err, ErrOwnerExists) && !errors.Is(err, ErrCodeDead) {
			t.Errorf("unexpected: %v", err)
		}
	}
	var rows int
	s.db.QueryRow("SELECT count(*) FROM person").Scan(&rows)
	if made != 1 || rows != 1 {
		t.Fatalf("%d made, %d rows", made, rows)
	}
}

func TestShortPasswordKeepsTries(t *testing.T) {
	t.Parallel()
	s, _ := newStore(t)
	code := newCode(t, s)
	if _, err := s.CreateOwner(t.Context(), wrongCode(code), "João", "1234567"); !errors.Is(err, ErrPasswordShort) {
		t.Fatal(err)
	}
	if _, err := s.CreateOwner(t.Context(), wrongCode(code), "", "12345678"); !errors.Is(err, ErrNameMissing) {
		t.Fatal(err)
	}
	if n := triesLeft(t, s); n != 10 {
		t.Fatalf("%d tries left", n)
	}
}

func TestWrongCodeMakesNoOwner(t *testing.T) {
	t.Parallel()
	s, _ := newStore(t)
	code := newCode(t, s)
	var wrong *CodeError
	if _, err := s.CreateOwner(t.Context(), wrongCode(code), "João", "correct horse"); !errors.As(err, &wrong) || wrong.Left != 9 {
		t.Fatal(err)
	}
	if has, _ := s.HasOwner(t.Context()); has {
		t.Fatal("there is an owner")
	}
}

func TestResetEndsSessions(t *testing.T) {
	t.Parallel()
	s, _ := newStore(t)
	p := addOwner(t, s, "João", "correct horse")
	a, _ := s.NewSession(t.Context(), p, "Mac")
	b, _ := s.NewSession(t.Context(), p, "iPhone")
	code := newCode(t, s)
	if _, err := s.ResetOwner(t.Context(), code, "short"); !errors.Is(err, ErrPasswordShort) {
		t.Fatal(err)
	}
	got, err := s.ResetOwner(t.Context(), code, "new password")
	if err != nil || got.ID != p.ID || got.Name != p.Name || got.Role != p.Role {
		t.Fatalf("%+v, %v", got, err)
	}
	for _, token := range []string{a, b} {
		if _, err := s.SessionPerson(t.Context(), token); !errors.Is(err, ErrNoSession) {
			t.Errorf("an old session: %v", err)
		}
	}
	if _, err := s.SignIn(t.Context(), "João", "correct horse"); !errors.Is(err, ErrWrongSignIn) {
		t.Errorf("the old password: %v", err)
	}
	if _, err := s.SignIn(t.Context(), "João", "new password"); err != nil {
		t.Errorf("the new password: %v", err)
	}
}

func TestResetCodeEndsAfterAnHour(t *testing.T) {
	t.Parallel()
	s, c := newStore(t)
	addOwner(t, s, "João", "correct horse")
	code := newCode(t, s)
	c.forward(59 * time.Minute)
	var wrong *CodeError
	if _, err := s.ResetOwner(t.Context(), wrongCode(code), "new password"); !errors.As(err, &wrong) {
		t.Fatalf("after 59 minutes: %v", err)
	}
	c.forward(2 * time.Minute)
	if _, err := s.ResetOwner(t.Context(), code, "new password"); !errors.Is(err, ErrCodeDead) {
		t.Fatalf("after 61 minutes: %v", err)
	}
}

func TestSetupCodeHasNoEnd(t *testing.T) {
	t.Parallel()
	s, c := newStore(t)
	code := newCode(t, s)
	c.forward(365 * 24 * time.Hour)
	if err := s.CheckCode(t.Context(), code); err != nil {
		t.Fatal(err)
	}
}

func TestResetWithoutOwner(t *testing.T) {
	t.Parallel()
	s, _ := newStore(t)
	if _, err := s.ResetOwner(t.Context(), newCode(t, s), "new password"); !errors.Is(err, ErrNoOwner) {
		t.Fatal(err)
	}
}

// A double tap, or two devices at the end of the setup: the later one must read
// that there is an owner, not that the code is bad.
func TestTheLaterOneReadsThatAnOwnerExists(t *testing.T) {
	t.Parallel()
	s, _ := newStore(t)
	code := newCode(t, s)
	errs := make([]error, 4)
	var all sync.WaitGroup
	for i := range errs {
		all.Go(func() { _, errs[i] = s.CreateOwner(t.Context(), code, "João", "correct horse") })
	}
	all.Wait()
	exists := 0
	for _, err := range errs {
		if errors.Is(err, ErrOwnerExists) {
			exists++
		} else if err != nil {
			t.Errorf("got %v", err)
		}
	}
	if exists != 3 {
		t.Fatalf("%d of 3 read that an owner exists", exists)
	}
}

// Somebody signs in with the old password while the owner sets a new one: the
// old password is correct when we look, but the session comes after the reset.
func TestSignInDuringAReset(t *testing.T) {
	t.Parallel()
	s, _ := newStore(t)
	addOwner(t, s, "João", "correct horse")
	thief, err := s.SignIn(t.Context(), "João", "correct horse")
	if err != nil {
		t.Fatal(err)
	}
	owner, err := s.ResetOwner(t.Context(), newCode(t, s), "new password")
	if err != nil {
		t.Fatal(err)
	}
	if token, err := s.NewSession(t.Context(), thief, "thief"); !errors.Is(err, ErrNoSession) || token != "" {
		t.Fatalf("a session from the old password: %q, %v", token, err)
	}
	if _, err := s.NewSession(t.Context(), owner, "Mac"); err != nil {
		t.Fatal(err)
	}
}

// A visitor who sends a code and hangs up while others calculate: no code was
// compared, so no try is gone.
func TestHangingUpCostsNoTry(t *testing.T) {
	t.Parallel()
	s, _ := newStore(t)
	code := newCode(t, s)
	for range cap(s.work) {
		s.work <- struct{}{} // all places are taken
	}
	for range 15 {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Millisecond)
		if err := s.CheckCode(ctx, wrongCode(code)); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
		cancel()
	}
	for range cap(s.work) {
		<-s.work
	}
	if n := triesLeft(t, s); n != 10 {
		t.Fatalf("%d tries left", n)
	}
	if err := s.CheckCode(t.Context(), code); err != nil {
		t.Fatal(err)
	}
}

// Setup creates a username. Existing sign-ins still accept an old full name.
func TestNewUsername(t *testing.T) {
	s, _ := newStore(t)
	code := newCode(t, s)
	for _, name := range []string{"Alex Smith", "Alex\tSmith", "Alex\u00a0Smith"} {
		if _, err := s.CreateOwner(t.Context(), code, name, "correct horse"); err == nil {
			t.Fatal("created a username with a space")
		}
	}
	p, err := s.CreateOwner(t.Context(), code, " João.S_2 ", "correct horse")
	if err != nil || p.Name != "joão.s_2" {
		t.Fatal(p, err)
	}
	if same, err := s.SignIn(t.Context(), "JOÃO.S_2", "correct horse"); err != nil || same != p {
		t.Fatal("case-sensitive username", err)
	}
}

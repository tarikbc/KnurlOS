package unlock

import (
	"context"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

func fake(t *testing.T) (*engine, *[]string) {
	root, _, _ := layout(t, 2)
	p, err := Discover(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	var calls []string
	e := &engine{dir: t.TempDir(), discover: func(context.Context) (Plan, error) { return p, nil }}
	e.open = func(_ context.Context, m Member, key []byte, ro bool) string {
		if string(key) != " test " || ro {
			t.Error("changed key or mode")
		}
		calls = append(calls, m.mapper())
		return ""
	}
	e.close = func(m Member) { calls = append(calls, "close "+m.mapper()) }
	e.mount = func(context.Context, Plan, bool) string { calls = append(calls, "mount"); return "" }
	return e, &calls
}
func TestOpenSequence(t *testing.T) {
	e, calls := fake(t)
	p, _ := e.status(t.Context())
	if _, err := e.begin(t.Context(), "old", []byte(" test "), false); err != ErrStale {
		t.Fatal(err)
	}
	op, err := e.begin(t.Context(), p.Revision, []byte(" test "), false)
	if err != nil || op.ID == "" {
		t.Fatal(op, err)
	}
	e.wait.Wait()
	if !slices.Equal(*calls, []string{"knurl-1", "knurl-2", "mount"}) {
		t.Fatal(*calls)
	}
	if b, _ := os.ReadFile(e.dir + "/state"); strings.Contains(string(b), " test ") {
		t.Fatal("secret on disk")
	}
}
func TestRepeatAfterTimeout(t *testing.T) {
	e, calls := fake(t)
	p, _ := e.status(t.Context())
	wake := make(chan struct{})
	old := e.open
	e.open = func(c context.Context, m Member, k []byte, ro bool) string { <-wake; return old(c, m, k, ro) }
	op, err := e.begin(t.Context(), p.Revision, []byte(" test "), false)
	if err != nil {
		t.Fatal(err)
	}
	again, err := e.begin(t.Context(), p.Revision, []byte(" test "), false)
	close(wake)
	e.wait.Wait()
	if err != nil || op.ID != again.ID || len(*calls) != 3 {
		t.Fatal(op, again, *calls, err)
	}
	after, err := e.begin(t.Context(), p.Revision, []byte(" test "), false)
	if err != nil || after.ID != op.ID {
		t.Fatal("replayed a finished request", after, err)
	}
}
func TestPrivateInput(t *testing.T) {
	c := exec.CommandContext(t.Context(), "cat")
	b, err := pipe(c, []byte(" a\nb "))
	if err != nil || string(b) != " a\nb " || strings.Contains(strings.Join(c.Args, " "), "a\nb") {
		t.Fatal("bad pipe")
	}
	for _, n := range []string{"524289", "-1", "0"} {
		if fits([]byte(`{"keyslots":{"0":{"kdf":{"type":"argon2id","memory":` + n + `}}}}`)) {
			t.Fatal(n)
		}
	}
	if !fits([]byte(`{"keyslots":{"0":{"kdf":{"type":"argon2id","memory":524288}}}}`)) {
		t.Fatal("512 MiB should fit")
	}
}
func TestPartial(t *testing.T) {
	for _, existing := range []bool{false, true} {
		e, calls := fake(t)
		old := e.discover
		e.discover = func(ctx context.Context) (Plan, error) {
			p, err := old(ctx)
			if existing {
				p.Members[0].State = "open"
				p.State = "partial"
			}
			return p, err
		}
		open := e.open
		e.open = func(c context.Context, m Member, k []byte, ro bool) string {
			if m.Number == 2 {
				return "wrong_secret"
			}
			return open(c, m, k, ro)
		}
		p, _ := e.status(t.Context())
		if _, err := e.begin(t.Context(), p.Revision, []byte(" test "), false); err != nil {
			t.Fatal(err)
		}
		e.wait.Wait()
		p, _ = e.status(t.Context())
		if p.Operation.Problem != "wrong_secret" || existing && len(*calls) > 0 || !existing && !slices.Equal(*calls, []string{"knurl-1", "close knurl-1"}) {
			t.Fatal(p, *calls)
		}
	}
}

func TestWaitingUnits(t *testing.T) {
	p := Plan{State: "closed", Units: []string{"photos.service"}}
	p.services(nil)
	if len(p.Waiting) != 1 {
		t.Fatal("no waiting service")
	}
	p.State = "open"
	p.services(map[string]string{Target: "active", "photos.service": "failed"})
	if len(p.Failed) != 1 || len(p.Waiting) != 0 {
		t.Fatal(p)
	}
	p.services(map[string]string{Target: "inactive", "photos.service": "active"})
	if p.State == "open" {
		t.Fatal("target did not start")
	}
}

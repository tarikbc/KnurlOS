package storage

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestOneStorageJob(t *testing.T) {
	j := newJournal(t.TempDir(), t.TempDir())
	p := Plan{ID: "AAAAAAAAAAAAAAAAAAAAAAAAAA", Actor: 1, Expires: time.Now().Add(time.Minute), Intent: Intent{Revision: "first", Action: "create", IDs: []string{"disk"}}}
	n := 0
	run := func(ctx context.Context, p Plan) error { n++; return checkpoint(ctx, "verifying", "mount", 1, 90) }
	a, err := j.begin(t.Context(), p, run)
	if err != nil {
		t.Fatal(err)
	}
	j.wg.Wait()
	if got, err := j.begin(t.Context(), p, run); err != nil || got.ID != a.ID || got.Phase != "complete" || n != 1 {
		t.Fatal(got, err, n)
	}
	p.Actor = 2
	if _, err = j.begin(t.Context(), p, run); err == nil {
		t.Fatal("changed owner")
	}
	p.Actor = 1
	p.ID = "BBBBBBBBBBBBBBBBBBBBBBBBBB"
	wait := make(chan bool)
	defer close(wait)
	if _, err = j.begin(t.Context(), p, func(ctx context.Context, _ Plan) error { <-wait; return nil }); err != nil {
		t.Fatal(err)
	}
	p.ID = "CCCCCCCCCCCCCCCCCCCCCCCCCC"
	if _, err = j.begin(t.Context(), p, run); err == nil {
		t.Fatal("second writer")
	}
	wait <- true
	j.wg.Wait()
	if n != 1 {
		t.Fatal(n)
	}
}
func TestReconcile(t *testing.T) {
	j := newJournal(t.TempDir(), t.TempDir())
	r := Receipt{ID: "AAAAAAAAAAAAAAAAAAAAAAAAAA", Actor: 1, Phase: "running", Action: "create", Step: "format", Member: 2}
	if err := j.write(r); err != nil {
		t.Fatal(err)
	}
	interrupted, err := j.latest()
	if err != nil || interrupted == nil || interrupted.Phase != "needs_review" || interrupted.Step != "format" || interrupted.Member != 2 {
		t.Fatal(interrupted, err)
	}
	if _, err = j.begin(t.Context(), Plan{ID: "BBBBBBBBBBBBBBBBBBBBBBBBBB", Actor: 1, Expires: time.Now().Add(time.Minute), Intent: Intent{Action: "create"}}, nil); err == nil {
		t.Fatal("automatic erase after interruption")
	}
}
func TestNoUnrecordedWrite(t *testing.T) {
	dir := t.TempDir()
	j := newJournal(filepath.Join(dir, "missing"), t.TempDir())
	_, err := j.begin(t.Context(), Plan{ID: "AAAAAAAAAAAAAAAAAAAAAAAAAA", Actor: 1, Expires: time.Now().Add(time.Minute), Intent: Intent{Action: "create"}}, nil)
	if err == nil || j.active.Load() {
		t.Fatal(err)
	}
}
func TestPaperGroups(t *testing.T) {
	a, err := NewPaper()
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewPaper()
	if err != nil || slices.Equal(a[:], b[:]) {
		t.Fatal("not independent")
	}
	for i, g := range a {
		if len(g) != 6 || !ValidGroup(g) || ValidGroup(g[:5]+string('0'+(g[5]-'0'+1)%10)) {
			t.Fatal(i)
		}
	}
	if !ValidGroup("054288") || ValidGroup("05823a") || ValidGroup("7103721") || ValidGroup("") {
		t.Fatal("group format")
	}
	if !validPaper([]byte(strings.Join(a[:], ""))) {
		t.Fatal("format mismatch")
	}
}
func TestLockAgainstOpener(t *testing.T) {
	root := t.TempDir()
	j := newJournal(root, root)
	locked, err := j.acquire()
	if err != nil {
		t.Fatal(err)
	}
	defer locked.Close()
	if _, err = os.Stat(filepath.Join(root, "lock")); err != nil {
		t.Fatal(err)
	}
	if _, err = j.acquire(); err == nil {
		t.Fatal("concurrent open")
	}
}

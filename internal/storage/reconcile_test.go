package storage

import (
	"context"
	"testing"
)

func TestReconcileRequiresNewEvidence(t *testing.T) {
	r := Receipt{ID: "AAAAAAAAAAAAAAAAAAAAAAAAAA", Actor: 1, Action: "create", Phase: "needs_review", Step: "services", Problem: "interrupted"}
	for _, tc := range []struct {
		label                  string
		match, online, checked bool
		step, want             string
	}{
		{"no matching job", false, true, true, "services", "needs_review"},
		{"services not started", true, false, true, "services", "needs_review"},
		{"layout unverified", true, true, false, "services", "needs_review"},
		{"still formatting", true, true, true, "format", "needs_review"},
		{"after all checks", true, true, true, "services", "complete"},
	} {
		r.Step = tc.step
		got := resolved(r, evidence{SameJob: tc.match, Online: tc.online, Verified: tc.checked})
		if got.ID != r.ID || got.Phase != tc.want {
			t.Fatal(tc.label, got)
		}
	}
}
func TestRecheckNeverStartsAWriter(t *testing.T) {
	j := newJournal(t.TempDir(), t.TempDir())
	r := Receipt{ID: "AAAAAAAAAAAAAAAAAAAAAAAAAA", Actor: 1, Action: "create", Phase: "running", Step: "format", Member: 2}
	if err := j.write(r); err != nil {
		t.Fatal(err)
	}
	calls := 0
	check := func(ctx context.Context, r Receipt, inv Inventory) (Receipt, error) { calls++; return r, nil }
	if _, err := j.recheck(t.Context(), r.ID, 2, Inventory{}, check); err == nil || calls != 0 {
		t.Fatal("wrong actor")
	}
	if _, err := j.recheck(t.Context(), r.ID, 1, Inventory{}, check); err != nil || calls != 1 {
		t.Fatal(err, calls)
	}
	last, err := j.latest()
	if err != nil || last.Phase != "needs_review" || last.Member != 2 || j.active.Load() {
		t.Fatal(last, err)
	}
}

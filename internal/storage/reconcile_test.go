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

func TestRetryProof(t *testing.T) {
	j := newJournal(t.TempDir(), t.TempDir())
	p := Plan{ID: "AAAAAAAAAAAAAAAAAAAAAAAAAA", Actor: 1, Intent: Intent{Action: "passphrase", Copies: 2}, Disks: []Disk{{ID: "a", Serial: "diskvalue", UUID: "disk-a", Size: 44}}}
	if err := j.startTrail(p); err != nil {
		t.Fatal(err)
	}
	if err := j.mark(p.ID, "stage", 1); err != nil {
		t.Fatal(err)
	}
	if err := j.mark(p.ID, "verify", 1); err != nil {
		t.Fatal(err)
	}
	trail, err := j.trail(p.ID)
	if err != nil || len(trail.Steps) != 2 || trail.Steps[0].Step != "stage" || !trail.same(p) {
		t.Fatal(trail, err)
	}
	p.Disks[0].UUID = "another"
	if trail.same(p) {
		t.Fatal("device substitution")
	}
	p.Disks[0].UUID = "disk-a"
	p.Actor++
	if trail.same(p) {
		t.Fatal("wrong owner")
	}
}
func TestResetEvidenceForPaper(t *testing.T) {
	c := careRecord{CareReport: CareReport{Recovery: "verified"}, Last: []Receipt{{Action: "check"}, {Action: "keycheck"}}}
	c.resetPaper()
	if len(c.Last) != 1 || c.Last[0].Action != "check" || c.Recovery != "" || !c.KeyAt.IsZero() {
		t.Fatal("new key inherited an old test")
	}
}
func TestInterruptedNonDestructiveCheck(t *testing.T) {
	r := Receipt{ID: "AAAAAAAAAAAAAAAAAAAAAAAAAA", Actor: 1, Phase: "needs_review", Action: "check", Step: "scrub", Problem: "interrupted"}
	got := resolved(r, evidence{SameJob: true, Online: true, Verified: true})
	if got.Phase != "failed" || got.Problem != "interrupted" {
		t.Fatal(got)
	}
}

func TestReviewedStopAfterPowerLoss(t *testing.T) {
	d := Disk{ID: "a", State: "blank", Number: 1, Size: 2 << 30, Serial: "sample"}
	p := Plan{ID: "AAAAAAAAAAAAAAAAAAAAAAAAAA", Actor: 1, Intent: Intent{Action: "create", Copies: 1}, Disks: []Disk{d}}
	tr := planTrail{ID: p.ID, Actor: 1, Action: "create", Members: targets(p)}
	r := Receipt{ID: p.ID, Actor: 1, Action: "create", Step: "format", Phase: "needs_review", Problem: "interrupted"}
	inv := Inventory{Disks: []Disk{d}}
	if !noCommit(r, tr, inv) {
		t.Fatal("unchanged disk could not leave interrupted setup")
	}
	inv.Disks[0].State = "encrypted"
	if noCommit(r, tr, inv) {
		t.Fatal("existing header requires review")
	}
	inv.Disks[0] = d
	inv.Disks[0].Serial = "swapped"
	if noCommit(r, tr, inv) {
		t.Fatal("substitution")
	}
	inv.Disks[0] = d
	r.Step = "filesystem"
	if noCommit(r, tr, inv) {
		t.Fatal("cannot infer unchanged files")
	}
	r.Step = "format"
	r.Action = "recovery"
	if noCommit(r, tr, inv) {
		t.Fatal("not a setup")
	}
}

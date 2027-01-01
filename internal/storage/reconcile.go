package storage

import (
	"context"
	"time"
)

type evidence struct{ SameJob, Online, Verified bool }

func resolved(r Receipt, proof evidence) Receipt {
	if r.Phase != "needs_review" || r.Problem != "interrupted" {
		return r
	}
	if r.Step == "accepted" {
		// Every operation syncs a separate write intent before the first mutation.
		r.Phase = "failed"
		return r
	}
	if r.Step == "services" && proof.SameJob && proof.Online && proof.Verified {
		r.Phase = "complete"
		r.Step = "done"
		r.Progress = 100
		r.Problem = ""
	}
	return r
}

type reconcileFunc func(context.Context, Receipt, Inventory) (Receipt, error)

var inspectResult func(context.Context, Receipt, Inventory) evidence

// Reconcile never invokes a disk operation. No observation alone can retry an
// interrupted erase, reenroll a changed device or accept an unverified layout.
func Reconcile(ctx context.Context, r Receipt, inv Inventory) (Receipt, error) {
	var observed evidence
	if inspectResult != nil && r.Step == "services" {
		observed = inspectResult(ctx, r, inv)
	}
	return resolved(r, observed), nil
}
func (j *journal) recheck(ctx context.Context, id string, actor int64, inv Inventory, verify reconcileFunc) (*Receipt, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.active.Load() {
		return nil, errWorking
	}
	f, err := j.acquire()
	if err != nil {
		return nil, err
	}
	defer f.Close()
	last, err := j.latest()
	if err != nil {
		return nil, err
	}
	if last == nil || last.Actor != actor || last.ID != id {
		return nil, errChanged
	}
	if last.Phase != "needs_review" {
		return last, nil
	}
	updated, err := verify(ctx, *last, inv)
	if err != nil {
		return nil, err
	}
	if updated.ID != id || updated.Actor != actor {
		return nil, errBinding
	}
	if updated.Phase != last.Phase {
		updated.At = time.Now().UTC()
		if err := j.write(updated); err != nil {
			return nil, err
		}
	}
	return &updated, nil
}

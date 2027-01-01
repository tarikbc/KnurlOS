package storage

import (
	"context"
	"github.com/tarikbc/KnurlOS/internal/file"
	"github.com/tarikbc/KnurlOS/internal/unlock"
	"os"
)

func storeEvidence(ctx context.Context, cfg unlock.Config, layout Layout) error {
	op, _ := ctx.Value(stepKey{}).(*operation)
	if op == nil {
		return errJournal
	}
	if file.Save(stateDir+"/verified-set", []byte(identity(op.current.ID, cfg, layout.Copies))) != nil {
		return errJournal
	}
	return nil
}
func init() {
	inspectResult = func(ctx context.Context, r Receipt, inv Inventory) evidence {
		var e evidence
		p, err := unlock.Status(ctx)
		if err != nil || p.State != "open" || !p.Mounted || p.ReadOnly || len(p.Waiting) > 0 || len(p.Failed) > 0 {
			return e
		}
		e.Online = true
		_, copies, err := currentSet(p, inv)
		if err != nil {
			return e
		}
		e.Verified = true
		b, err := os.ReadFile(stateDir + "/verified-set")
		e.SameJob = err == nil && string(b) == identity(r.ID, p.Config, copies)
		return e
	}
}

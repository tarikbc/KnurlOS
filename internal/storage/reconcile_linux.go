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
		if r.Action == "check" {
			trail, err := jobs.trail(r.ID)
			if err != nil || len(trail.Members) != len(p.Members) {
				return e
			}
			for _, s := range mustStores(ctx) {
				if s.ID == p.Config.Filesystem && s.Work == "" && s.Problem == "" {
					e.SameJob = true
					e.Verified = true
				}
			}
			return e
		}
		last, err := knownLayout(p.Config)
		if err != nil || last.Copies != copies {
			return e
		}
		if shouldSaveSettings(p.Recovery) {
			marker, err := os.ReadFile(ownerMarker)
			if err != nil || !validDisplayName(string(marker)) {
				return e
			}
			root, err := os.OpenRoot(unlock.MountPoint)
			if err != nil {
				return e
			}
			defer root.Close()
			raw, err := readSnapshot(root)
			if err != nil {
				return e
			}
			var devices []Disk
			for _, d := range inv.Disks {
				if d.State == "managed" {
					devices = append(devices, d)
				}
			}
			saved, err := decodeSettings(raw, p.Config.Filesystem, devices)
			if err != nil || saved.Owner != string(marker) {
				return e
			}
		}
		e.Verified = true
		b, err := os.ReadFile(stateDir + "/verified-set")
		e.SameJob = err == nil && string(b) == identity(r.ID, p.Config, copies)
		return e
	}
}

// Resolve only an explicitly requested, abandoned first format on unchanged
// candidates. Other interruptions stay blocked. This path never grants a
// write, changes a header or calls any operation runner.
func inspectUnwritten(ctx context.Context, r Receipt, inv Inventory) (Receipt, error) {
	t, err := jobs.trail(r.ID)
	if err != nil {
		return r, err
	}
	if r.Action != "create" || r.Step != "format" || len(t.Steps) != 0 || !unused(configPath) {
		return r, nil
	}
	for _, m := range t.Members {
		if m.Container != "" {
			return r, nil
		}
		for i, d := range inv.Disks {
			if d.ID != m.ID {
				continue
			}
			if d.State != "blank" && (d.State != "unknown" || d.Reason != "inspect") {
				return r, nil
			}
			if d.Size != m.Size || identity(d.WWN, d.Serial, d.PartUUID, d.Start) != m.Device {
				return r, nil
			}
			f, e := Pin(d)
			if e != nil {
				return r, e
			}
			sig, e := probeVolume(ctx, f, d)
			clean := e == nil && sig.kind == "blank" && sameBlock(ctx, d, f)
			f.Close()
			if !clean {
				return r, nil
			}
			inv.Disks[i].State = "blank"
		}
	}
	if noCommit(r, t, inv) {
		r.Phase = "failed"
	}
	return r, nil
}

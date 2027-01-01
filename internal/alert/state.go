// Package alert turns fresh evidence into incident transitions. An absent
// observation is never enough to announce that a problem went away.
package alert

import (
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"slices"
	"time"

	"github.com/tarikbc/KnurlOS/internal/delivery"
	"github.com/tarikbc/KnurlOS/internal/judge"
	"github.com/tarikbc/KnurlOS/internal/look"
)

type Change = delivery.Change
type Incident = delivery.Change

type Snapshot struct {
	At           time.Time
	Findings     []judge.Finding
	Facts        look.Facts
	Lock         string
	AddressKnown bool
}

// One family, one notification tag per object. Never forward the object's
// name, device ID, label, path, journal text, or arguments to the gate.
type rule struct{ family, destination string }

const (
	disks   = "/#server/disks"
	jobs    = "/#server/jobs"
	address = "/#server/address"
)

var rules = map[string]rule{
	"storage.locked":   {"lock", "/#home"},
	"storage.full":     {"space", disks},
	"storage.gone":     {"mount", disks},
	"storage.readonly": {"readonly", disks},
	"storage.faults":   {"filesystem", disks},
	"disk.gone":        {"missing", disks},
	"raid.missing":     {"mirror", disks},
	"disk.failing":     {"health", disks},
	"disk.old":         {"health", disks},
	"disk.hot":         {"temperature", disks},
	"job.failed":       {"backup", jobs},
	"job.late":         {"backup", jobs},
	"job.skipped":      {"backup", jobs},
	"job.stopped":      {"backup", jobs},
	"address.ends":     {"certificate", address},
	"address.ended":    {"certificate", address},
	"address.missing":  {"certificate", address},
}

func identity(family, about string) string {
	sum := sha256.Sum256([]byte(family + "\x00" + about))
	return hex.EncodeToString(sum[:16])
}
func fresh(at, now time.Time, limit time.Duration) bool {
	age := now.Sub(at)
	return !at.IsZero() && age >= -5*time.Second && age <= limit
}

// Changes returns only new, changed and proven resolved incidents. A person
// can have two failing disks, or a failed job and an unrelated late job.
func Changes(previous []Incident, s Snapshot, now time.Time) []Change {
	const recent = 30 * time.Second
	if !fresh(s.At, now, recent) {
		return nil
	}
	f := s.Facts
	observed := map[string]bool{}
	current := map[string]Change{}
	seen := func(family, about string) { observed[identity(family, about)] = true }
	haveDisks := f.Disks.Problem == "" && fresh(f.Disks.At, now, recent)
	haveStorage := haveDisks && f.Storages.Problem == "" && fresh(f.Storages.At, now, recent)
	haveHealth := haveDisks && f.Health.Problem == "" && fresh(f.Health.At, now, judge.FreshHealth)
	haveJobs := f.Jobs.Problem == "" && fresh(f.Jobs.At, now, recent)
	if haveDisks {
		for _, d := range f.Disks.Values {
			if d.Early {
				continue
			}
			about := "disk:" + d.ID
			seen("missing", about)
			h, ok := f.Health.Values[d.ID]
			if haveHealth && ok && !h.Asleep && h.Problem == "" && h.Read.IsZero() {
				seen("health", about)
				if h.Temp > 0 && h.TempLimit > 0 {
					seen("temperature", about)
				}
			}
		}
	}
	if haveStorage {
		for _, v := range f.Storages.Values {
			if v.Problem != "" {
				continue
			}
			about := "storage:" + v.ID
			seen("mount", about)
			seen("readonly", about)
			if v.Free+v.Used > 0 {
				seen("space", about)
			}
			if v.Counted && v.Have >= v.Want && !v.Lost {
				seen("mirror", about)
			}
			if v.Faults != nil {
				seen("filesystem", about)
				for _, id := range v.Disks {
					seen("filesystem", "disk:"+id)
				}
			}
		}
	}
	if haveJobs {
		for _, j := range f.Jobs.Values {
			if j.Result == "ok" && j.Timer != "off" && j.Timer != "stopped" {
				seen("backup", "job:"+j.ID)
			}
		}
	}
	if s.AddressKnown {
		seen("certificate", "")
	}
	switch s.Lock {
	case "closed", "opening", "mount", "mounting", "missing":
		s.Findings = append(slices.Clone(s.Findings), judge.Finding{Key: "storage.locked", Light: "warn"})
	case "open":
		seen("lock", "")
	case "off", "":
		if haveStorage {
			seen("lock", "")
		}
	}
	for _, finding := range s.Findings {
		r, ok := rules[finding.Key]
		if !ok {
			continue
		}
		id := identity(r.family, finding.About)
		switch r.family {
		case "health", "temperature", "space", "filesystem", "certificate":
			if !observed[id] {
				continue
			}
		case "backup":
			if !haveJobs {
				continue
			}
		case "lock":
			if s.Lock == "open" || s.Lock == "unknown" || s.Lock == "partial" || ((s.Lock == "off" || s.Lock == "") && !haveStorage) {
				continue
			}
		default:
			if !haveStorage {
				continue
			}
		}
		if old, ok := current[id]; ok && (old.Severity == "bad" || old.Severity == finding.Light) {
			continue
		}
		current[id] = Change{ID: id, Key: finding.Key, Severity: finding.Light, Transition: "open", Destination: r.destination, At: now}
	}
	for _, old := range previous {
		if next, ok := current[old.ID]; ok {
			if old.Severity == next.Severity && old.Key == next.Key {
				delete(current, old.ID)
			}
		} else if observed[old.ID] {
			old.At, old.Transition = now, "resolved"
			current[old.ID] = old
		}
	}
	out := make([]Change, 0, len(current))
	for _, id := range slices.Sorted(maps.Keys(current)) {
		out = append(out, current[id])
	}
	return out
}

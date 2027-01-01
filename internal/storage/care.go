package storage

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tarikbc/KnurlOS/internal/look"
)

type careRecord struct {
	CareReport
	Set                        string
	Last                       []Receipt
	Filesystem, CorrectedStats string
	Damage                     bool
	Previous                   map[int]string
}

func (c *careRecord) mark(action string, now time.Time) {
	c.Last = slices.DeleteFunc(c.Last, func(r Receipt) bool { return r.Action == action })
	c.Last = append(c.Last, Receipt{Action: action, Phase: "complete", At: now})
}
func (c careRecord) report(s *Summary) {
	s.Care = &c.CareReport
	for _, r := range c.Last {
		if r.Phase == "complete" && r.Action == "check" {
			s.LastCheck = r.At
		}
	}
}

// Due plans work on registered members only. The timer runs at night. The
// worker must still check the lock, active mount and power of every member.
func Due(now time.Time, inv Inventory, last []Receipt) []Intent {
	var ids []string
	for _, d := range inv.Disks {
		if d.State == "managed" {
			ids = append(ids, d.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	// Use calendar days. Timer jitter must not skip a day.
	day := func(t time.Time) time.Time {
		y, m, d := t.UTC().Date()
		return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	}
	var due []Intent
	for _, task := range []struct {
		action string
		days   int
	}{
		{"settings", 1}, {"check", 30}, {"keycheck", 30}, {"selftest", 7},
	} {
		if !slices.ContainsFunc(last, func(r Receipt) bool {
			return r.Action == task.action && r.Phase == "complete" && !r.At.After(now) && day(r.At).AddDate(0, 0, task.days).After(day(now))
		}) {
			due = append(due, Intent{Action: task.action, IDs: slices.Clone(ids), Revision: inv.Revision})
		}
	}
	return due
}

var errAsleep = errors.New("asleep")
var errSmart = errors.New("smart_failed")
var errPowerUnknown = errors.New("power_unknown")
var errDamage = errors.New("damage")
var errVerifyScrub = errors.New("check_incomplete")

func powerResult(code int, output []byte) error {
	if code == 3 || code == 2 && (bytes.Contains(output, []byte("STANDBY mode")) || bytes.Contains(output, []byte("SLEEP mode"))) {
		return errAsleep
	}
	if code == 5 {
		return errPowerUnknown
	}
	var report struct {
		Tool struct {
			Code *int `json:"exit_status"`
		} `json:"smartctl"`
		Health *struct {
			Passed bool `json:"passed"`
		} `json:"smart_status"`
	}
	if code != 0 || json.Unmarshal(output, &report) != nil || report.Tool.Code == nil || *report.Tool.Code != 0 || report.Health != nil && !report.Health.Passed {
		return errSmart
	}
	return nil
}

// An exit code alone cannot distinguish a clean pass from a repaired copy.
// Require actual counters or an explicit clean summary from the foreground run.
func scrubResult(code int, out []byte) (uint64, error) {
	if code == 3 {
		return 0, errDamage
	}
	if code != 0 {
		return 0, errVerifyScrub
	}
	var n uint64
	var clean, corrected, uncorrectable bool
	for line := range strings.Lines(string(out)) {
		key, val, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			continue
		}
		val = strings.TrimSpace(val)
		if key == "Error summary" && val == "no errors found" {
			clean = true
			continue
		}
		x, e := strconv.ParseUint(val, 10, 64)
		switch key {
		case "corrected_errors", "Corrected":
			if e != nil || corrected {
				return 0, errVerifyScrub
			}
			n = x
			corrected = true
		case "uncorrectable_errors", "Uncorrectable":
			if x > 0 {
				return 0, errDamage
			}
			if e != nil || uncorrectable {
				return 0, errVerifyScrub
			}
			uncorrectable = true
		case "unverified_errors", "Unverified", "malloc_errors":
			if e != nil || x != 0 {
				return 0, errVerifyScrub
			}
		}
	}
	if !clean && !(corrected && uncorrectable) {
		return 0, errVerifyScrub
	}
	return n, nil
}

// Suppress a kernel counter only if all its errors match the verified scrub
// corrections. A changed counter or a different filesystem is new evidence.
func (c *careRecord) recordCounters(s look.Storage, n uint64) {
	var count uint64
	for _, x := range s.Faults {
		count += x
	}
	if n > 0 && count == n {
		c.CorrectedStats = identity(s.Disks, s.Faults)
	}
}
func (c careRecord) matches(s look.Storage) string {
	if c.Filesystem == "" || s.ID != c.Filesystem {
		return ""
	}
	if c.Damage {
		return "damage"
	}
	if c.File == "running" {
		return "running"
	}
	if c.File == "complete" {
		if c.CorrectedStats == identity(s.Disks, s.Faults) {
			return "repaired"
		}
		if len(s.Faults) == 0 {
			return "verified"
		}
	}
	return ""
}

// A successful smartctl command merely started the test. A finished result
// has to be a new short-test record. Keep only a digest of the old row, not
// the SMART log or its failure locations.
func selfResult(raw []byte, before string) (string, string) {
	type number struct {
		Value *int `json:"value"`
	}
	type entry struct {
		Type   number  `json:"type"`
		Hours  *uint64 `json:"lifetime_hours"`
		Status number  `json:"status"`
	}
	var log struct {
		ATA struct {
			Standard struct {
				Count *int    `json:"count"`
				Table []entry `json:"table"`
			} `json:"standard"`
		} `json:"ata_smart_self_test_log"`
	}
	if json.Unmarshal(raw, &log) != nil || log.ATA.Standard.Count == nil {
		return "", "unknown"
	}
	table := log.ATA.Standard
	if *table.Count == 0 {
		return identity(0), "unknown"
	}
	if len(table.Table) == 0 {
		return "", "unknown"
	}
	recent := table.Table[0]
	stamp := identity(*table.Count, recent)
	if before == "" || before == stamp || recent.Type.Value == nil || *recent.Type.Value != 1 || recent.Hours == nil || recent.Status.Value == nil {
		return stamp, "unknown"
	}
	switch *recent.Status.Value >> 4 {
	case 0:
		if *recent.Status.Value == 0 {
			return stamp, "complete"
		}
	case 15:
		return stamp, "started"
	case 3, 4, 5, 6, 7, 8:
		return stamp, "failed"
	}
	return stamp, "unknown"
}

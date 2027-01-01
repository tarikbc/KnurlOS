package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tarikbc/KnurlOS/internal/look"
)

func TestCareSchedule(t *testing.T) {
	inv := Inventory{Revision: "now", Disks: []Disk{
		{ID: "a", Number: 1, State: "managed"}, {ID: "other", Number: 3, State: "kept"}, {ID: "b", Number: 2, State: "managed"},
	}}
	now := time.Date(2027, 1, 4, 1, 0, 0, 0, time.UTC)
	var history []Receipt
	for _, in := range Due(now, inv, nil) {
		if !slices.Equal(in.IDs, []string{"a", "b"}) || in.Revision != inv.Revision {
			t.Fatal(in)
		}
		history = append(history, Receipt{Action: in.Action, Phase: "complete", At: now})
	}
	if len(history) != 4 {
		t.Fatal(history)
	}
	for _, tc := range []struct {
		days int
		want []string
	}{
		{0, nil}, {1, []string{"settings"}}, {7, []string{"settings", "selftest"}}, {30, []string{"settings", "check", "keycheck", "selftest"}},
	} {
		var got []string
		for _, in := range Due(now.AddDate(0, 0, tc.days), inv, history) {
			got = append(got, in.Action)
		}
		if !slices.Equal(got, tc.want) {
			t.Fatalf("after %d days got %v", tc.days, got)
		}
	}
	for i := range history {
		history[i].Phase = "failed"
	}
	if len(Due(now, inv, history)) != 4 || len(Due(now, Inventory{}, nil)) != 0 {
		t.Fatal("failed or absent storage is not successful evidence")
	}
}

func TestSleepingMember(t *testing.T) {
	for _, tc := range []struct {
		code int
		out  string
		want error
	}{
		{3, "", errAsleep},
		{2, `{"smartctl":{"messages":[{"string":"Device is in STANDBY mode"}]}}`, errAsleep},
		{2, "", errSmart},
		{5, `{"smartctl":{"exit_status":5}}`, errPowerUnknown},
		{0, `{"smartctl":{"exit_status":0},"smart_status":{"passed":true}}`, nil},
		{0, `{"smartctl":{"exit_status":0},"smart_status":{"passed":false}}`, errSmart},
		{0, `{}`, errSmart},
	} {
		if got := powerResult(tc.code, []byte(tc.out)); !errors.Is(got, tc.want) {
			t.Fatalf("code %d: got %v want %v", tc.code, got, tc.want)
		}
	}
}

func TestCareScrub(t *testing.T) {
	for _, tc := range []struct {
		code    int
		output  string
		repairs uint64
		problem error
	}{
		{0, "corrected_errors: 2\nuncorrectable_errors: 0\nunverified_errors: 0\n", 2, nil},
		{0, "Corrected: 1\nUncorrectable: 0\nUnverified: 0", 1, nil},
		{0, "Error summary:    no errors found", 0, nil},
		{0, "uncorrectable_errors: 1", 0, errDamage},
		{3, "", 0, errDamage},
		{0, "corrected_errors: 1\nuncorrectable_errors: 0\nunverified_errors: 4", 0, errVerifyScrub},
		{0, "", 0, errVerifyScrub},
		{1, "no errors found", 0, errVerifyScrub},
	} {
		n, err := scrubResult(tc.code, []byte(tc.output))
		if n != tc.repairs || !errors.Is(err, tc.problem) {
			t.Fatalf("%q: got %d %v", tc.output, n, err)
		}
	}
}

func TestQuietDiskCare(t *testing.T) {
	now := time.Now().UTC()
	old := careRecord{Set: "private-member-id"}
	old.mark("check", now)
	old.mark("selftest", now)
	old.mark("selftest", now.Add(7*24*time.Hour))
	if len(old.Last) != 2 {
		t.Fatal("duplicate check history")
	}
	old.State = "deferred"
	old.Problem = "asleep"
	s := Summary{}
	old.report(&s)
	if s.Care == nil || s.Care.State != "deferred" || s.LastCheck != now || !s.LastManualCheck.IsZero() {
		t.Fatal(s)
	}
	b, err := json.Marshal(s)
	if err != nil || strings.Contains(string(b), old.Set) {
		t.Fatal("exposed an internal disk identity")
	}
}

func TestCareNewResult(t *testing.T) {
	sample := func(hours, status int) []byte {
		return []byte(fmt.Sprintf(`{"ata_smart_self_test_log":{"standard":{"count":8,"table":[{"type":{"value":1},"lifetime_hours":%d,"status":{"value":%d}}]}}}`, hours, status))
	}
	before, state := selfResult(sample(41, 0), "")
	if before == "" || state != "unknown" {
		t.Fatal("no starting observation")
	}
	for _, tc := range []struct {
		out  []byte
		want string
	}{
		{sample(41, 0), "unknown"}, {sample(51, 0), "complete"}, {sample(51, 112), "failed"}, {sample(51, 241), "started"}, {nil, "unknown"},
	} {
		if _, got := selfResult(tc.out, before); got != tc.want {
			t.Fatalf("got %s, want %s", got, tc.want)
		}
	}
}

func TestCareNewCounter(t *testing.T) {
	s := look.Storage{ID: "mounted", Disks: []string{"disk"}, Faults: map[string]uint64{"disk": 1}}
	c := careRecord{Filesystem: s.ID}
	c.File = "complete"
	c.recordCounters(s, 1)
	if c.matches(s) != "repaired" {
		t.Fatal("verified repair missing")
	}
	s.Faults["disk"]++
	if c.matches(s) != "" {
		t.Fatal("a new error was suppressed")
	}
	c.Damage = true
	if c.matches(s) != "damage" {
		t.Fatal("lost a confirmed problem")
	}
	s.ID = "different"
	if c.matches(s) != "" {
		t.Fatal("old result on a new volume")
	}
}

package alert

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/tarikbc/KnurlOS/internal/judge"
	"github.com/tarikbc/KnurlOS/internal/look"
)

var now = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)

func sample() Snapshot {
	var f look.Facts
	f.Disks.At = now
	f.Disks.Values = []look.Disk{{ID: "private serial"}}
	f.Storages.At = now
	f.Storages.Values = []look.Storage{{ID: "private volume", Disks: []string{"private serial"}, Used: 84, Free: 16}}
	f.Health.At = now
	f.Health.Values = map[string]look.Health{"private serial": {Temp: 36}}
	f.Jobs.At = now
	f.Jobs.Values = []look.Job{{ID: "private backup", Result: "ok"}}
	return Snapshot{At: now, Facts: f, Lock: "open", AddressKnown: true}
}

func TestOneAlert(t *testing.T) {
	s := sample()
	s.Facts.Storages.Values[0].Used = 85
	s.Facts.Storages.Values[0].Free = 15
	s.Findings = judge.Judge(s.Facts, nil, now)
	s.Findings = append(s.Findings, s.Findings...)
	got := Changes(nil, s, now)
	if len(got) != 1 || got[0].Severity != "warn" || got[0].Key != "storage.full" || got[0].Transition != "open" || got[0].Destination != "/#server/disks" {
		t.Fatalf("85%%: %+v", got)
	}
	if b, _ := json.Marshal(got); strings.Contains(string(b), "private") {
		t.Fatal("private identity in alert")
	}
	repeated := []Incident{got[0]}
	if n := Changes(repeated, s, now); len(n) != 0 {
		t.Fatalf("duplicate: %+v", n)
	}
	s.Facts.Storages.Values[0].Used = 95
	s.Facts.Storages.Values[0].Free = 5
	s.Findings = judge.Judge(s.Facts, nil, now)
	second := Changes(repeated, s, now.Add(time.Second))
	if len(second) != 1 || second[0].ID != got[0].ID || second[0].Severity != "bad" || second[0].Transition != "open" {
		t.Fatalf("95%%: %+v", second)
	}
	restored := Changes([]Incident{second[0]}, sample(), now.Add(time.Second))
	if len(restored) != 1 || restored[0].ID != got[0].ID || restored[0].Transition != "resolved" {
		t.Fatal(restored)
	}
}

func TestUnknownIsNotRecovery(t *testing.T) {
	s := sample()
	s.Facts.Jobs.Values[0].Result = "failed"
	s.Facts.Health.Values["private serial"] = look.Health{Failing: true}
	s.Lock = "closed"
	s.Findings = append(judge.Judge(s.Facts, nil, now), judge.Finding{Key: "address.ends", Light: "warn"})
	active := Changes(nil, s, now)
	if len(active) != 4 {
		t.Fatalf("expected 4: %+v", active)
	}
	if n := Changes(nil, s, now.Add(2*time.Minute)); len(n) != 0 {
		t.Fatalf("stale: %+v", n)
	}
	before := []Incident(active)
	for _, s := range []Snapshot{
		{At: now},
		func() Snapshot {
			x := sample()
			x.Facts.Health.Values["private serial"] = look.Health{Asleep: true}
			x.Facts.Jobs.Values[0].Result = "running"
			x.Lock = "opening"
			x.AddressKnown = false
			return x
		}(),
		func() Snapshot {
			x := sample()
			x.Facts.Health.At = now.Add(-3 * time.Minute)
			x.Facts.Jobs.Problem = look.Timeout
			x.Lock = "unknown"
			x.AddressKnown = false
			return x
		}(),
		func() Snapshot {
			x := sample()
			x.Facts.Health.Values = nil
			x.Facts.Jobs.Values = nil
			x.Lock = "partial"
			x.AddressKnown = false
			return x
		}(),
	} {
		if n := Changes(before, s, now); len(n) != 0 {
			t.Fatalf("false recovery: %+v", n)
		}
	}
	if n := Changes(before, sample(), now); len(n) != 4 {
		t.Fatalf("confirmed recovery: %+v", n)
	}
}

func TestSeveralCauses(t *testing.T) {
	s := sample()
	s.Facts.Jobs.Values[0].Result = "failed"
	s.Facts.Jobs.Values = append(s.Facts.Jobs.Values, look.Job{ID: "another", Result: "ok", Every: 60000, End: now.Add(-2 * time.Hour)})
	s.Facts.Health.Values["private serial"] = look.Health{Bad: 3}
	s.Findings = append(judge.Judge(s.Facts, nil, now), judge.Finding{Key: "app.sick", Light: "warn", About: "app:private app"})
	got := Changes(nil, s, now)
	if len(got) != 3 {
		t.Fatalf("two jobs and one drive: %+v", got)
	}
	for i, a := range got {
		for _, b := range got[i+1:] {
			if a.ID == b.ID {
				t.Fatal("unrelated incidents collapsed")
			}
		}
	}
	s.Facts.Health.Values["private serial"] = look.Health{Failing: true, Bad: 3}
	s.Findings = judge.Judge(s.Facts, nil, now)
	n := Changes([]Incident(got), s, now)
	if len(n) != 1 || n[0].Key != "disk.failing" || n[0].Transition != "open" {
		t.Fatalf("a worse fault should replace the warning: %+v", n)
	}
}

// Transitional states are not proof of either a fresh lock or recovery.
func TestNoExtraLockWhileOpening(t *testing.T) {
	closed := Snapshot{At: now, Lock: "closed"}
	first := Changes(nil, closed, now)
	if len(first) != 1 {
		t.Fatalf("lock: %+v", first)
	}
	for _, state := range []string{"opening", "mount", "mounting", "partial", "unknown"} {
		s := Snapshot{At: now, Lock: state, Findings: []judge.Finding{{Key: "storage.locked", Light: "warn"}}}
		for _, prev := range [][]Incident{nil, first} {
			if got := Changes(prev, s, now); len(got) > 0 {
				t.Fatalf("%s generated an extra notification: %v", state, got)
			}
		}
	}
}

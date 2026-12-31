package people

import (
	"errors"
	"testing"
	"time"

	"github.com/tarikbc/KnurlOS/internal/judge"
)

func disk(id, serial, in string, spare int) judge.Known {
	return judge.Known{Kind: "disk", ID: id, Serial: serial, Size: 12, In: in, Spare: spare}
}

func byID(all []judge.Known) map[string]judge.Known {
	m := map[string]judge.Known{}
	for _, k := range all {
		m[k.ID] = k
	}
	return m
}

func keep(t *testing.T, s *Store, seen ...judge.Known) map[string]judge.Known {
	t.Helper()
	all, err := s.Keep(t.Context(), seen)
	if err != nil {
		t.Fatal(err)
	}
	return byID(all)
}

// A disk keeps its number, also when its neighbour is gone.
func TestDiskNumbers(t *testing.T) {
	s, _ := newStore(t)
	storage := judge.Known{Kind: "storage", ID: "data", Name: "data"}
	all := keep(t, s, disk("b", "9PX4", "data", 1), disk("a", "7KD2", "data", 1), storage)
	if all["a"].Number != 1 || all["b"].Number != 2 || all["data"].Number != 0 || all["data"].Name != "data" {
		t.Errorf("%+v", all)
	}
	all = keep(t, s, disk("c", "0000", "data", 1), disk("b", "9PX4", "data", 1))
	if all["a"].Number != 1 || all["b"].Number != 2 || all["c"].Number != 3 || len(all) != 4 {
		t.Errorf("%+v", all)
	}
	if err := s.Forget(t.Context(), "a"); err != nil {
		t.Fatal(err)
	}
	if err := s.Forget(t.Context(), "a"); !errors.Is(err, ErrNotKnown) {
		t.Errorf("a second time: %v", err)
	}
	if all = keep(t, s, disk("d", "zz", "", 0)); all["d"].Number != 1 {
		t.Errorf("the free number: %+v", all)
	}
	system := judge.Known{Kind: "disk", ID: "card", Serial: "00", System: true}
	if all = keep(t, s, system, disk("e", "zz", "", 0)); all["card"].Number != 0 || all["e"].Number != 4 {
		t.Errorf("the disk of the system has no number: %+v", all)
	}
	system.System = false
	if all = keep(t, s, system); all["card"].Number != 5 {
		t.Errorf("a disk like the others now: %+v", all)
	}
	if known, err := s.Known(t.Context()); err != nil || len(known) != 6 {
		t.Errorf("%+v %v", known, err)
	}
}

func TestKnownIsWrittenRarely(t *testing.T) {
	s, c := newStore(t)
	writes := func() (n int) {
		if err := s.db.QueryRow("SELECT total_changes()").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	keep(t, s, disk("a", "1", "data", 1), disk("b", "2", "data", 1))
	first := writes()
	for range 1000 {
		c.forward(59 * time.Minute / 1000)
		keep(t, s, disk("a", "1", "data", 1), disk("b", "2", "data", 1))
	}
	if n := writes() - first; n != 0 {
		t.Errorf("%d writes in 59 minutes", n)
	}
	c.forward(2 * time.Minute)
	if all := keep(t, s, disk("a", "1", "data", 1), disk("b", "2", "data", 1)); !all["a"].Last.Equal(c.now) || writes() == first {
		t.Errorf("after an hour: %+v", all["a"])
	}
	// A change that the next fault depends on does not wait.
	if all := keep(t, s, disk("a", "1", "data", 0)); all["a"].Spare != 0 || all["b"].Spare != 1 {
		t.Errorf("%+v", all)
	}
	if known, _ := s.Known(t.Context()); byID(known)["a"].Spare != 0 {
		t.Errorf("not saved: %+v", known)
	}
	c.now = c.now.AddDate(-3, 0, 0) // the clock was wrong before
	if all := keep(t, s, disk("a", "1", "data", 0)); !all["a"].Last.Equal(c.now) {
		t.Errorf("after the clock went back: %+v", all["a"])
	}
}

// The owner forgets a storage: its disks are then only disks.
func TestForgetStorage(t *testing.T) {
	s, _ := newStore(t)
	keep(t, s, disk("a", "1", "data", 1), judge.Known{Kind: "storage", ID: "data", Name: "data"})
	if err := s.Forget(t.Context(), "data"); err != nil {
		t.Fatal(err)
	}
	if known, err := s.Known(t.Context()); err != nil || len(known) != 1 || known[0].In != "" || known[0].Spare != 0 {
		t.Errorf("%+v %v", known, err)
	}
}

// A storage that has no disk any more is history.
func TestOldStorageGoes(t *testing.T) {
	s, _ := newStore(t)
	keep(t, s, disk("a", "1", "old", 0), judge.Known{Kind: "storage", ID: "old", Name: "old"})
	all := keep(t, s, disk("a", "1", "new", 0), judge.Known{Kind: "storage", ID: "new", Name: "new"})
	if _, ok := all["old"]; ok || len(all) != 2 {
		t.Errorf("%+v", all)
	}
}

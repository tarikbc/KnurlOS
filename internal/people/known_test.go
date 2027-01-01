package people

import (
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/tarikbc/KnurlOS/internal/judge"
)

func disk(id, serial, in string, spare int) judge.Known {
	k := judge.Known{Kind: "disk", ID: id, Serial: serial, Size: 12}
	if in != "" {
		k.In = []judge.Place{{Storage: in, Spare: spare, Disks: 2}}
	}
	return k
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
	all, err := s.Keep(t.Context(), seen, nil)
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
	if all := keep(t, s, disk("a", "1", "data", 0)); all["a"].In[0].Spare != 0 || all["b"].In[0].Spare != 1 {
		t.Errorf("%+v", all)
	}
	if known, _ := s.Known(t.Context()); byID(known)["a"].In[0].Spare != 0 {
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
	if known, err := s.Known(t.Context()); err != nil || len(known) != 1 || len(known[0].In) != 0 {
		t.Errorf("%+v %v", known, err)
	}
}

// A disk can have two storages. Nothing changes, so nothing is written, also if the
// page is open all day.
func TestTwoStoragesOnOneDisk(t *testing.T) {
	s, c := newStore(t)
	card := disk("card", "0", "", 0)
	card.In = []judge.Place{{Storage: "home", Disks: 1}, {Storage: "root", Disks: 1}}
	seen := []judge.Known{card, {Kind: "storage", ID: "home", Name: "home"}, {Kind: "storage", ID: "root", Name: "root", System: true}}
	all := keep(t, s, seen...)
	if len(all) != 3 || !slices.Equal(all["card"].In, card.In) {
		t.Errorf("%+v", all)
	}
	var before, after int
	s.db.QueryRow("SELECT total_changes()").Scan(&before)
	for range 300 {
		c.forward(10 * time.Second)
		keep(t, s, seen...)
	}
	if s.db.QueryRow("SELECT total_changes()").Scan(&after); after != before {
		t.Errorf("%d writes in 50 minutes", after-before)
	}
	if known, err := s.Known(t.Context()); err != nil || !slices.Equal(byID(known)["card"].In, card.In) {
		t.Errorf("%+v %v", known, err)
	}
	if err := s.Forget(t.Context(), "home"); err != nil {
		t.Fatal(err)
	}
	if known, _ := s.Known(t.Context()); !slices.Equal(byID(known)["card"].In, card.In[1:]) || len(known) != 2 {
		t.Errorf("%+v", known)
	}
}

// What a disk said about itself is written when it says something else, and not
// each time that it says it.
func TestKeepWhatADiskSaid(t *testing.T) {
	s, c := newStore(t)
	a := disk("a", "1", "data", 1)
	if all := keep(t, s, a); !all["a"].Read.IsZero() {
		t.Errorf("it never said something: %+v", all["a"])
	}
	a.Read = c.now
	if all := keep(t, s, a); !all["a"].Read.Equal(c.now) {
		t.Errorf("the first time: %+v", all["a"])
	}
	var before, after int
	s.db.QueryRow("SELECT total_changes()").Scan(&before)
	for range 50 {
		c.forward(time.Minute)
		a.Read = c.now
		keep(t, s, a)
	}
	if s.db.QueryRow("SELECT total_changes()").Scan(&after); after != before {
		t.Errorf("%d writes for the same words", after-before)
	}
	a.Failing, a.Bad = true, 8
	keep(t, s, a)
	known, err := s.Known(t.Context())
	if k := byID(known)["a"]; err != nil || !k.Failing || k.Bad != 8 || !k.Read.Equal(c.now) {
		t.Errorf("%+v %v", k, err)
	}
}

func TestReplacedDiskGoes(t *testing.T) {
	s, _ := newStore(t)
	keep(t, s, disk("a", "1", "data", 1), disk("b", "2", "data", 1), judge.Known{Kind: "storage", ID: "data", Name: "data"})
	all, err := s.Keep(t.Context(), []judge.Known{disk("a", "1", "data", 1), disk("c", "3", "data", 1)}, []string{"b"})
	if k := byID(all); err != nil || len(all) != 3 || k["b"].ID != "" || k["c"].Number != 2 {
		t.Errorf("%+v %v", all, err)
	}
	if known, _ := s.Known(t.Context()); len(known) != 3 {
		t.Errorf("not saved: %+v", known)
	}
}

// The disk of the system can be full, or only open to read. This is when the owner
// needs the panel, so it must go on with what it knows.
func TestNothingCanBeSaved(t *testing.T) {
	s, c := newStore(t)
	p := addOwner(t, s, "Ana", "correct horse")
	token, err := s.NewSession(t.Context(), p, "iPhone")
	if err != nil {
		t.Fatal(err)
	}
	keep(t, s, disk("a", "1", "data", 1), disk("b", "2", "data", 1))
	if _, err := s.db.Exec("PRAGMA query_only = ON"); err != nil {
		t.Fatal(err)
	}
	c.forward(2 * seenEvery)
	if got, err := s.SessionPerson(t.Context(), token); err != nil || got.ID != p.ID {
		t.Errorf("signed out: %+v %v", got, err)
	}
	all, err := s.Keep(t.Context(), []judge.Known{disk("a", "1", "data", 0), disk("c", "3", "data", 0)}, []string{"b"})
	if k := byID(all); err != nil || len(all) != 2 || len(k["a"].In) != 1 || k["a"].Number != 1 || k["a"].In[0].Spare != 0 || k["c"].Number != 2 {
		t.Errorf("%+v %v", all, err)
	}
	if err := s.Forget(t.Context(), "a"); err == nil || errors.Is(err, ErrNotKnown) { // the owner asked for this one
		t.Errorf("nobody says that it did not work: %v", err)
	}
}

// A panel of an older version had one storage for each disk.
func TestOldKnownTable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "panel.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range append(slices.Clone(steps[:2]), `INSERT INTO known VALUES ('disk', 'a', '', 1, 0, '7KD2', 12, 'data', 1, 1, 2), ('disk', 'b', '', 2, 0, '9PX4', 12, 'data', 1, 1, 2),
		('disk', 'c', '', 3, 0, '', 12, '', 0, 1, 2), ('storage', 'data', 'data', 0, 0, '', 0, '', 0, 1, 2)`, "PRAGMA user_version = 2") {
		if _, err := db.Exec(text); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	known, err := s.Known(t.Context())
	k := byID(known)
	if err != nil || len(known) != 4 || k["b"].Number != 2 || !slices.Equal(k["b"].In, []judge.Place{{Storage: "data", Spare: 1, Disks: 2}}) || len(k["c"].In) != 0 || !k["a"].Read.IsZero() {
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

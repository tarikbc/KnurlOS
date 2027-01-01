package people

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"reflect"
	"slices"
	"time"

	"github.com/tarikbc/KnurlOS/internal/judge"
)

// ErrNotKnown is for a disk or a storage that the panel does not look for.
var ErrNotKnown = errors.New("the panel does not know this disk or storage")

// keepEvery is how often the panel writes that everything is still here. Each
// write wakes a disk.
const keepEvery = time.Hour

type queries interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// Known gives the storages and the disks that were here before.
func (s *Store) Known(ctx context.Context) ([]judge.Known, error) { return known(ctx, s.db) }

func known(ctx context.Context, db queries) (all []judge.Known, err error) {
	in, err := places(ctx, db)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, "SELECT kind, id, name, number, system, serial, size, last, failing, bad, read FROM known ORDER BY kind, number, id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k judge.Known
		var size, last, bad, read int64
		if err := rows.Scan(&k.Kind, &k.ID, &k.Name, &k.Number, &k.System, &k.Serial, &size, &last, &k.Failing, &bad, &read); err != nil {
			return nil, err
		}
		k.Size, k.Last, k.Bad = uint64(size), time.Unix(last, 0), uint64(bad)
		if read != 0 {
			k.Read = time.Unix(read, 0)
		}
		if k.Kind == "disk" {
			k.In = in[k.ID]
		}
		all = append(all, k)
	}
	return all, rows.Err()
}

func places(ctx context.Context, db queries) (map[string][]judge.Place, error) {
	rows, err := db.QueryContext(ctx, "SELECT disk, storage, spare, disks FROM place ORDER BY disk, storage")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	in := map[string][]judge.Place{}
	for rows.Next() {
		var disk string
		var p judge.Place
		if err := rows.Scan(&disk, &p.Storage, &p.Spare, &p.Disks); err != nil {
			return nil, err
		}
		in[disk] = append(in[disk], p)
	}
	return in, rows.Err()
}

// Keep saves what is here now, without the disks that are replaced, and gives all
// that we know. It writes only if something is new, and then once in an hour. If
// it cannot write, for example because the disk is full, its answer is still true.
func (s *Store) Keep(ctx context.Context, seen []judge.Known, replaced []string) ([]judge.Known, error) {
	all, err := s.Known(ctx)
	if err != nil || len(replaced) == 0 && !s.changed(all, seen) {
		return all, err
	}
	now := s.Now().Truncate(time.Second)
	next := merged(all, seen, replaced, now)
	s.saved(ctx, s.change(ctx, func(tx *sql.Tx) error {
		if all, err = known(ctx, tx); err != nil { // another request can be faster
			return err
		}
		next = merged(all, seen, replaced, now)
		return save(ctx, tx, all, next, seen)
	}))
	return next, nil
}

// merged gives what we know after this look.
func merged(all, seen []judge.Known, replaced []string, now time.Time) []judge.Known {
	next := slices.DeleteFunc(slices.Clone(all), func(k judge.Known) bool { return k.Kind == "disk" && slices.Contains(replaced, k.ID) })
	for _, k := range numbered(next, seen) {
		k.Last = now
		if i := slices.IndexFunc(next, same(k)); i >= 0 {
			next[i] = k
		} else {
			next = append(next, k)
		}
	}
	// A storage without a disk is history: a new file system took its place.
	used := func(id string) bool {
		return slices.ContainsFunc(next, func(d judge.Known) bool {
			return slices.ContainsFunc(d.In, func(p judge.Place) bool { return p.Storage == id })
		})
	}
	return slices.DeleteFunc(slices.Clone(next), func(k judge.Known) bool { return k.Kind == "storage" && !used(k.ID) })
}

func save(ctx context.Context, tx *sql.Tx, all, next, seen []judge.Known) error {
	do := func(query string, args ...any) error {
		_, err := tx.ExecContext(ctx, query, args...)
		return err
	}
	for _, k := range all {
		if !slices.ContainsFunc(next, same(k)) {
			if err := errors.Join(do("DELETE FROM known WHERE kind = ? AND id = ?", k.Kind, k.ID), do("DELETE FROM place WHERE ? = 'disk' AND disk = ?", k.Kind, k.ID)); err != nil {
				return err
			}
		}
	}
	for _, k := range next {
		if !slices.ContainsFunc(seen, same(k)) {
			continue
		}
		read := int64(0)
		if !k.Read.IsZero() {
			read = k.Read.Unix()
		}
		if err := do(`INSERT INTO known (kind, id, name, number, system, serial, size, first, last, failing, bad, read)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (kind, id) DO UPDATE SET name = excluded.name, number = excluded.number, system = excluded.system, serial = excluded.serial,
				size = excluded.size, last = excluded.last, failing = excluded.failing, bad = excluded.bad, read = excluded.read`,
			k.Kind, k.ID, k.Name, k.Number, k.System, k.Serial, int64(k.Size), k.Last.Unix(), k.Last.Unix(), k.Failing, int64(k.Bad), read); err != nil {
			return err
		}
		if k.Kind != "disk" {
			continue
		}
		if err := do("DELETE FROM place WHERE disk = ?", k.ID); err != nil {
			return err
		}
		for _, p := range k.In {
			if err := do("INSERT INTO place (disk, storage, spare, disks) VALUES (?, ?, ?, ?)", k.ID, p.Storage, p.Spare, p.Disks); err != nil {
				return err
			}
		}
	}
	return nil
}

func same(a judge.Known) func(judge.Known) bool {
	return func(b judge.Known) bool { return a.Kind == b.Kind && a.ID == b.ID }
}

// changed says that the file does not have what is here now.
func (s *Store) changed(all, seen []judge.Known) bool {
	now := s.Now()
	return slices.ContainsFunc(seen, func(k judge.Known) bool {
		i := slices.IndexFunc(all, same(k))
		if i < 0 {
			return true
		}
		old := all[i]
		age := now.Sub(old.Last)
		if age >= keepEvery || age <= -keepEvery || !slices.Equal(k.In, old.In) { // or the clock was wrong before
			return true
		}
		// A new time alone is nothing new.
		if k.Read.IsZero() == old.Read.IsZero() {
			k.Read = old.Read
		}
		k.Number, k.Last, k.In, old.In = old.Number, old.Last, nil, nil
		return !reflect.DeepEqual(k, old)
	})
}

// numbered gives each new disk the lowest free number, in the order of the serial
// numbers. The one disk of the system has a name and needs no number.
func numbered(all, seen []judge.Known) []judge.Known {
	seen = slices.Clone(seen)
	slices.SortStableFunc(seen, func(a, b judge.Known) int { return cmp.Compare(a.Serial, b.Serial) })
	used := map[int]bool{}
	for i, k := range seen {
		if old := slices.IndexFunc(all, same(k)); old >= 0 {
			seen[i].Number = all[old].Number
		}
	}
	for _, k := range slices.Concat(all, seen) {
		used[k.Number] = true
	}
	for i, k := range seen {
		if k.Kind != "disk" || k.System || k.Number > 0 {
			continue
		}
		n := 1
		for used[n] {
			n++
		}
		seen[i].Number, used[n] = n, true
	}
	return seen
}

// Forget is for a disk or a storage that is gone for good.
func (s *Store) Forget(ctx context.Context, id string) error {
	return s.change(ctx, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, "DELETE FROM known WHERE id = ?", id)
		if err != nil {
			return err
		}
		if n, err := r.RowsAffected(); err != nil || n == 0 {
			return errors.Join(ErrNotKnown, err)
		}
		_, err = tx.ExecContext(ctx, "DELETE FROM place WHERE disk = ?1 OR storage = ?1", id)
		return err
	})
}

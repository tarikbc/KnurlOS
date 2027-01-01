package people

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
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
	rows, err := db.QueryContext(ctx, "SELECT kind, id, name, number, system, serial, size, storage, spare, last FROM known ORDER BY kind, number, id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k judge.Known
		var size, last int64
		if err := rows.Scan(&k.Kind, &k.ID, &k.Name, &k.Number, &k.System, &k.Serial, &size, &k.In, &k.Spare, &last); err != nil {
			return nil, err
		}
		k.Size, k.Last = uint64(size), time.Unix(last, 0)
		all = append(all, k)
	}
	return all, rows.Err()
}

// Keep saves what is here now and gives all that we know. It writes only if
// something is new, and then once in an hour.
func (s *Store) Keep(ctx context.Context, seen []judge.Known) ([]judge.Known, error) {
	all, err := s.Known(ctx)
	if err != nil || !s.changed(all, seen) {
		return all, err
	}
	err = s.change(ctx, func(tx *sql.Tx) error {
		if all, err = known(ctx, tx); err != nil { // another request can be faster
			return err
		}
		now := s.Now().Unix()
		for _, k := range numbered(all, seen) {
			if _, err := tx.ExecContext(ctx, `INSERT INTO known (kind, id, name, number, system, serial, size, storage, spare, first, last)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT (kind, id) DO UPDATE SET name = excluded.name, number = excluded.number, system = excluded.system,
					serial = excluded.serial, size = excluded.size, storage = excluded.storage, spare = excluded.spare, last = excluded.last`,
				k.Kind, k.ID, k.Name, k.Number, k.System, k.Serial, int64(k.Size), k.In, k.Spare, now, now); err != nil {
				return err
			}
		}
		// A storage without a disk is history: a new file system took its place.
		if _, err := tx.ExecContext(ctx, `DELETE FROM known WHERE kind = 'storage'
			AND id NOT IN (SELECT storage FROM known WHERE kind = 'disk')`); err != nil {
			return err
		}
		all, err = known(ctx, tx)
		return err
	})
	return all, err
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
		k.Number, k.Last = old.Number, old.Last
		return k != old || age >= keepEvery || age <= -keepEvery // the clock was wrong before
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
		_, err = tx.ExecContext(ctx, "UPDATE known SET storage = '', spare = 0 WHERE storage = ?", id)
		return err
	})
}

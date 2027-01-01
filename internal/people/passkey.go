package people

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/tarikbc/KnurlOS/internal/passkey"
)

// Device is the part of a passkey that the account page can show.
type Device struct {
	ID      []byte     `json:"id"`
	Name    string     `json:"name"`
	Domain  string     `json:"domain"`
	Created time.Time  `json:"created"`
	Used    *time.Time `json:"used,omitempty"`
}

func (s *Store) Devices(ctx context.Context, p Person) ([]Device, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id,name,domain,created,used FROM passkey WHERE person=? ORDER BY created,id", p.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	devices := []Device{}
	for rows.Next() {
		var d Device
		var created int64
		var used sql.NullInt64
		if err := rows.Scan(&d.ID, &d.Name, &d.Domain, &created, &used); err != nil {
			return nil, err
		}
		d.Created = time.Unix(created, 0)
		if used.Valid {
			u := time.Unix(used.Int64, 0)
			d.Used = &u
		}
		devices = append(devices, d)
	}
	return devices, rows.Err()
}

// A concurrent reset, removal or sign-in must not revive an old credential.
func changedOne(r sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err == nil && n != 1 {
		return ErrWrongSignIn
	}
	return err
}

func (s *Store) AddPasskey(ctx context.Context, p Person, domain, name string, k passkey.Key) error {
	if err := checkName(name); err != nil {
		return err
	}
	return changedOne(s.db.ExecContext(ctx, `INSERT INTO passkey (id,person,domain,key,count,name,created)
 SELECT ?,id,?,?,?,?,? FROM person WHERE id=? AND generation=? ON CONFLICT(id) DO NOTHING`,
		k.ID, domain, k.Public, k.Count, cleanName(name), s.Now().Unix(), p.ID, p.generation))
}

func (s *Store) RemovePasskey(ctx context.Context, p Person, id []byte) error {
	return changedOne(s.db.ExecContext(ctx, "DELETE FROM passkey WHERE person=? AND id=?", p.ID, id))
}

func (s *Store) Passkey(ctx context.Context, domain string, id []byte) (k passkey.Key, p Person, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT k.id,k.key,k.count,p.id,p.name,p.role,p.generation
 FROM passkey k JOIN person p ON p.id=k.person WHERE k.domain=? AND k.id=?`, domain, id).
		Scan(&k.ID, &k.Public, &k.Count, &p.ID, &p.Name, &p.Role, &p.generation)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrWrongSignIn
	}
	return
}

func (s *Store) UsedPasskey(ctx context.Context, p Person, k passkey.Key, count uint32) error {
	return changedOne(s.db.ExecContext(ctx, `UPDATE passkey SET count=?, used=?
 WHERE person=? AND id=? AND key=? AND count=?`, count, s.Now().Unix(), p.ID, k.ID, k.Public, k.Count))
}

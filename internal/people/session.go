package people

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"time"
)

var ErrNoSession = errors.New("no session")

const (
	sessionLife = 30 * 24 * time.Hour // without use
	seenEvery   = time.Hour           // how often a use is written to the disk
)

func tokenHash(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

// NewSession signs a person in on one device. The file keeps only a hash of the
// token. It fails if the password changed after we found the person.
func (s *Store) NewSession(ctx context.Context, p Person, device string) (string, error) {
	b := make([]byte, 32)
	rand.Read(b)
	token, now := base64.RawURLEncoding.EncodeToString(b), s.Now()
	err := s.change(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "DELETE FROM session WHERE seen <= ?", now.Add(-sessionLife).Unix()); err != nil {
			return err
		}
		r, err := tx.ExecContext(ctx, `INSERT INTO session (token_hash, person, device, created, seen)
			SELECT ?, id, ?, ?, ? FROM person WHERE id = ? AND generation = ?`,
			tokenHash(token), device, now.Unix(), now.Unix(), p.ID, p.generation)
		if err != nil {
			return err
		}
		if n, err := r.RowsAffected(); err != nil || n == 0 {
			return errors.Join(ErrNoSession, err)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return token, nil
}

// SessionPerson finds who a token belongs to.
func (s *Store) SessionPerson(ctx context.Context, token string) (Person, error) {
	var p Person
	var last int64
	err := s.db.QueryRowContext(ctx, `SELECT person.id, person.name, person.role, person.generation, session.seen
		FROM session JOIN person ON person.id = session.person WHERE token_hash = ?`, tokenHash(token)).
		Scan(&p.ID, &p.Name, &p.Role, &p.generation, &last)
	if errors.Is(err, sql.ErrNoRows) {
		return Person{}, ErrNoSession
	} else if err != nil {
		return Person{}, err
	}
	now := s.Now()
	quiet := now.Sub(time.Unix(last, 0))
	if quiet >= sessionLife {
		return Person{}, errors.Join(ErrNoSession, s.EndSession(ctx, token))
	}
	// A time in the future comes from a wrong clock that is correct now.
	if quiet >= seenEvery || quiet <= -seenEvery {
		_, err := s.db.ExecContext(ctx, "UPDATE session SET seen = ? WHERE token_hash = ?", now.Unix(), tokenHash(token))
		s.saved(ctx, err)
	}
	return p, nil
}

// EndSession signs one device out.
func (s *Store) EndSession(ctx context.Context, token string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM session WHERE token_hash = ?", tokenHash(token))
	return err
}

// FreshSession checks the actual password or passkey sign-in, not the last
// request made by a browser that still has the session cookie.
func (s *Store) FreshSession(ctx context.Context, token string, limit time.Duration) bool {
	var created int64
	if err := s.db.QueryRowContext(ctx, "SELECT created FROM session WHERE token_hash = ?", tokenHash(token)).Scan(&created); err != nil {
		return false
	}
	age := s.Now().Sub(time.Unix(created, 0))
	return age >= 0 && age < limit
}

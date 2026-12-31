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
// token.
func (s *Store) NewSession(ctx context.Context, person int64, device string) (string, error) {
	b := make([]byte, 32)
	rand.Read(b)
	token, now := base64.RawURLEncoding.EncodeToString(b), s.Now()
	err := s.change(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "DELETE FROM session WHERE seen <= ?", now.Add(-sessionLife).Unix()); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "INSERT INTO session (token_hash, person, device, created, seen) VALUES (?, ?, ?, ?, ?)",
			tokenHash(token), person, device, now.Unix(), now.Unix())
		return err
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
	err := s.db.QueryRowContext(ctx, `SELECT person.id, person.name, person.role, session.seen
		FROM session JOIN person ON person.id = session.person WHERE token_hash = ?`, tokenHash(token)).
		Scan(&p.ID, &p.Name, &p.Role, &last)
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
		if _, err := s.db.ExecContext(ctx, "UPDATE session SET seen = ? WHERE token_hash = ?", now.Unix(), tokenHash(token)); err != nil {
			return Person{}, err
		}
	}
	return p, nil
}

// EndSession signs one device out.
func (s *Store) EndSession(ctx context.Context, token string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM session WHERE token_hash = ?", tokenHash(token))
	return err
}

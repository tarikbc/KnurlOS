package people

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"
	"unicode"
)

// CodeError says that a code is wrong, and how many tries are left.
type CodeError struct{ Left int }

func (e *CodeError) Error() string { return fmt.Sprintf("wrong code, %d tries left", e.Left) }

var (
	ErrUsernameSpace = errors.New("a username cannot contain spaces")
	ErrCodeDead      = errors.New("the code does not work any more")
	ErrOwnerExists   = errors.New("there is an owner already")
	ErrNoOwner       = errors.New("there is no owner")
)

const (
	codeLetters = "ABCDEFGHJKMNPQRSTUVWXYZ23456789" // without letters that look like others
	codeSize    = 6
	codeTries   = 10
	resetLife   = time.Hour
)

// NewCode makes the code for the first setup, or for a forgotten password when
// an owner exists. An older code stops working.
func (s *Store) NewCode(ctx context.Context) (string, error) {
	letters := make([]byte, codeSize)
	for i := range letters {
		n, _ := rand.Int(rand.Reader, big.NewInt(int64(len(codeLetters))))
		letters[i] = codeLetters[n.Int64()]
	}
	hash, err := s.hash(ctx, string(letters))
	if err != nil {
		return "", err
	}
	// Before the setup a code has no end. One statement decides this, because
	// the setup can end at the same moment.
	_, err = s.db.ExecContext(ctx, `INSERT OR REPLACE INTO code (id, hash, tries, ends)
		SELECT 1, ?, ?, CASE WHEN EXISTS (SELECT 1 FROM person WHERE role = 'owner') THEN ? END`,
		hash, codeTries, s.Now().Add(resetLife).Unix())
	return string(letters[:3]) + "-" + string(letters[3:]), err
}

// plainCode removes what people add when they type a code.
func plainCode(code string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || unicode.Is(unicode.Dash, r) {
			return -1
		}
		return unicode.ToUpper(r)
	}, code)
}

// testCode compares a code with the saved one, and gives the saved hash. It
// takes one try before it compares, so many requests at the same time do not
// get more tries. A correct code gets its try back.
func (s *Store) testCode(ctx context.Context, code string) (hash string, err error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	var left int
	// If the visitor hangs up during this line, we must still know that the try is gone.
	err = s.db.QueryRowContext(context.WithoutCancel(ctx), `UPDATE code SET tries = tries - 1
		WHERE id = 1 AND tries > 0 AND (ends IS NULL OR ends > ?) RETURNING hash, tries`, s.Now().Unix()).Scan(&hash, &left)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrCodeDead
	} else if err != nil {
		return "", err
	}
	ok, err := s.matches(ctx, hash, plainCode(code))
	if err == nil && !ok {
		return "", &CodeError{left}
	}
	// The code is correct, or nobody compared it because the visitor hung up.
	// The visitor can also hang up now, and the try must still come back.
	_, back := s.db.ExecContext(context.WithoutCancel(ctx), "UPDATE code SET tries = tries + 1 WHERE hash = ?", hash)
	if err = errors.Join(err, back); err != nil {
		return "", err
	}
	return hash, nil
}

// useCode deletes the code. It fails if somebody else used it in the meantime.
func useCode(ctx context.Context, tx *sql.Tx, hash string) error {
	r, err := tx.ExecContext(ctx, "DELETE FROM code WHERE hash = ?", hash)
	if err != nil {
		return err
	}
	if n, err := r.RowsAffected(); err != nil || n == 0 {
		return errors.Join(ErrCodeDead, err)
	}
	return nil
}

// CheckCode says if this is the code for the first setup.
func (s *Store) CheckCode(ctx context.Context, code string) error {
	if has, err := s.HasOwner(ctx); err != nil {
		return err
	} else if has {
		return ErrOwnerExists
	}
	_, err := s.testCode(ctx, code)
	return s.ownerFirst(ctx, err)
}

// CreateOwner makes the first person. It works one time.
func (s *Store) CreateOwner(ctx context.Context, code, name, password string) (Person, error) {
	// Normalize only new usernames. Older accounts can still sign in with
	// their original full name, and recovery keeps that name unchanged.
	name = nameKey(name)
	if strings.ContainsRune(name, ' ') {
		return Person{}, ErrUsernameSpace
	}
	if err := errors.Join(checkName(name), checkPassword(password)); err != nil {
		return Person{}, err
	}
	if has, err := s.HasOwner(ctx); err != nil {
		return Person{}, err
	} else if has {
		return Person{}, ErrOwnerExists
	}
	saved, err := s.testCode(ctx, code)
	if err != nil {
		return Person{}, s.ownerFirst(ctx, err)
	}
	hash, err := s.hash(ctx, password)
	if err != nil {
		return Person{}, err
	}
	var p Person
	err = s.change(ctx, func(tx *sql.Tx) error {
		if err := useCode(ctx, tx, saved); err != nil {
			return err
		}
		p, err = s.insert(ctx, tx, Owner, name, hash)
		return err
	})
	if err != nil {
		return Person{}, s.ownerFirst(ctx, err)
	}
	return p, nil
}

// ownerFirst explains why a code is dead: somebody else just finished the setup.
func (s *Store) ownerFirst(ctx context.Context, err error) error {
	if errors.Is(err, ErrCodeDead) {
		if has, _ := s.HasOwner(ctx); has {
			return ErrOwnerExists
		}
	}
	return err
}

// ResetOwner gives the owner a new password and signs all their devices out.
func (s *Store) ResetOwner(ctx context.Context, code, password string) (Person, error) {
	if err := checkPassword(password); err != nil {
		return Person{}, err
	}
	if has, err := s.HasOwner(ctx); err != nil {
		return Person{}, err
	} else if !has {
		return Person{}, ErrNoOwner
	}
	saved, err := s.testCode(ctx, code)
	if err != nil {
		return Person{}, err
	}
	hash, err := s.hash(ctx, password)
	if err != nil {
		return Person{}, err
	}
	p := Person{Role: Owner}
	err = s.change(ctx, func(tx *sql.Tx) error {
		if err := useCode(ctx, tx, saved); err != nil {
			return err
		}
		err := tx.QueryRowContext(ctx, `UPDATE person SET password = ?, generation = generation + 1
			WHERE role = 'owner' RETURNING id, name, generation`, hash).Scan(&p.ID, &p.Name, &p.generation)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "DELETE FROM passkey WHERE person = ?", p.ID); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "DELETE FROM session WHERE person = ?", p.ID)
		return err
	})
	if err != nil {
		return Person{}, err
	}
	return p, nil
}

package people

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"unicode/utf8"
)

// Role says what a person may do.
type Role string

const (
	Owner  Role = "owner"
	Family Role = "family"
)

// Person is somebody who can sign in.
type Person struct {
	ID   int64
	Name string
	Role Role

	generation int64 // of the password
}

var (
	ErrWrongSignIn   = errors.New("the name or the password is wrong")
	ErrNameMissing   = errors.New("the name is empty")
	ErrNameLong      = errors.New("the name is too long")
	ErrPasswordShort = errors.New("the password is too short")
	ErrPasswordLong  = errors.New("the password is too long")
)

const (
	nameMax     = 60   // characters
	passwordMin = 8    // characters
	passwordMax = 1024 // bytes
)

// database is the file, or a transaction on it.
type database interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// cleanName removes spaces around the name and makes runs of spaces one space.
func cleanName(name string) string { return strings.Join(strings.Fields(name), " ") }

func nameKey(name string) string { return strings.ToLower(cleanName(name)) }

func checkName(name string) error {
	switch n := utf8.RuneCountInString(cleanName(name)); {
	case n == 0:
		return ErrNameMissing
	case n > nameMax:
		return ErrNameLong
	}
	return nil
}

func checkPassword(password string) error {
	switch {
	case utf8.RuneCountInString(password) < passwordMin:
		return ErrPasswordShort
	case len(password) > passwordMax:
		return ErrPasswordLong
	}
	return nil
}

// add checks and saves a new person.
func (s *Store) add(ctx context.Context, db database, role Role, name, password string) (Person, error) {
	if err := errors.Join(checkName(name), checkPassword(password)); err != nil {
		return Person{}, err
	}
	hash, err := s.hash(ctx, password)
	if err != nil {
		return Person{}, err
	}
	return s.insert(ctx, db, role, name, hash)
}

func (s *Store) insert(ctx context.Context, db database, role Role, name, hash string) (Person, error) {
	p := Person{Name: cleanName(name), Role: role, generation: 1}
	r, err := db.ExecContext(ctx, "INSERT INTO person (name, name_key, role, password, created) VALUES (?, ?, ?, ?, ?)",
		p.Name, nameKey(name), string(role), hash, s.Now().Unix())
	if err != nil {
		return Person{}, err
	}
	p.ID, err = r.LastInsertId()
	return p, err
}

// HasOwner says if the first setup is done.
func (s *Store) HasOwner(ctx context.Context) (bool, error) {
	var has bool
	err := s.db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM person WHERE role = 'owner')").Scan(&has)
	return has, err
}

// SignIn finds the person with this name and password. An unknown name and a
// wrong password give the same error after the same time.
func (s *Store) SignIn(ctx context.Context, name, password string) (Person, error) {
	var p Person
	var saved string
	err := s.db.QueryRowContext(ctx, "SELECT id, name, role, generation, password FROM person WHERE name_key = ?", nameKey(name)).
		Scan(&p.ID, &p.Name, &p.Role, &p.generation, &saved)
	known := err == nil
	if errors.Is(err, sql.ErrNoRows) {
		saved = noPassword
	} else if err != nil {
		return Person{}, err
	}
	ok, err := s.matches(ctx, saved, password)
	if err != nil {
		return Person{}, err
	}
	if !known || !ok {
		return Person{}, ErrWrongSignIn
	}
	return p, nil
}

// Package people keeps the persons, their sessions and the setup code.
package people

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"time"

	_ "modernc.org/sqlite" // the database driver
)

// Store is the file with the people. It is safe for use from many places at the
// same time.
type Store struct {
	Now func() time.Time

	db   *sql.DB
	work chan struct{} // one place for each password that may be calculated now
}

// steps change the tables. A new version adds a step at the end and never
// changes an old one.
var steps = []string{`
CREATE TABLE person (
	id         INTEGER PRIMARY KEY,
	name       TEXT NOT NULL,
	name_key   TEXT NOT NULL UNIQUE,
	role       TEXT NOT NULL CHECK (role IN ('owner', 'family')),
	password   TEXT NOT NULL,
	created    INTEGER NOT NULL,
	generation INTEGER NOT NULL DEFAULT 1 -- goes up with each new password
) STRICT;
CREATE UNIQUE INDEX one_owner ON person (role) WHERE role = 'owner';
CREATE TABLE session (
	token_hash BLOB PRIMARY KEY,
	person     INTEGER NOT NULL REFERENCES person ON DELETE CASCADE,
	device     TEXT NOT NULL,
	created    INTEGER NOT NULL,
	seen       INTEGER NOT NULL
) STRICT;
CREATE TABLE code (
	id    INTEGER PRIMARY KEY CHECK (id = 1),
	hash  TEXT NOT NULL,
	tries INTEGER NOT NULL,
	ends  INTEGER
) STRICT;
`, `
CREATE TABLE known ( -- disks and storages that must not go without a word
	kind    TEXT NOT NULL CHECK (kind IN ('disk', 'storage')),
	id      TEXT NOT NULL,
	name    TEXT NOT NULL,
	number  INTEGER NOT NULL, -- "Disk 2", 0 without one
	system  INTEGER NOT NULL,
	serial  TEXT NOT NULL,
	size    INTEGER NOT NULL,
	storage TEXT NOT NULL,    -- of a disk
	spare   INTEGER NOT NULL, -- disks of this storage that could stop
	first   INTEGER NOT NULL,
	last    INTEGER NOT NULL,
	PRIMARY KEY (kind, id)
) STRICT;
`}

// Open opens the file, and makes it if it does not exist.
func Open(path string) (*Store, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	// SQLite gives its two extra files the rights of the main file.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	f.Close()

	settings := url.Values{"_txlock": {"immediate"}, "_pragma": {
		"busy_timeout(5000)", "journal_mode(WAL)", "synchronous(FULL)", "foreign_keys(ON)",
	}}
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: path, RawQuery: settings.Encode()}).String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{Now: time.Now, db: db, work: make(chan struct{}, 2)}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) migrate() error {
	return s.change(context.Background(), func(tx *sql.Tx) error {
		var version int
		if err := tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
			return err
		}
		for ; version < len(steps); version++ {
			if _, err := tx.Exec(steps[version]); err != nil {
				return err
			}
			// A pragma takes no values, so the number is in the text.
			if _, err := tx.Exec("PRAGMA user_version = " + strconv.Itoa(version+1)); err != nil {
				return err
			}
		}
		return nil
	})
}

// change runs f in one transaction. All of it is saved, or nothing.
func (s *Store) change(ctx context.Context, f func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := f(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// Close saves everything and closes the file.
func (s *Store) Close() error { return s.db.Close() }

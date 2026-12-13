// Package store opens the one SQLite file that holds everything saved (docs/GO_PLAN.md section 5).
// The tables are the Python version's, unchanged, so today's file is opened as it is.
package store

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite" // the driver, pure Go: the binary stays one static file
)

// Memory is the path of a database that lives in memory only, for tests.
const Memory = ":memory:"

const schema = `
CREATE TABLE IF NOT EXISTS users (
    id INTEGER PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    password TEXT NOT NULL,          -- see identity.HashPassword
    admin INTEGER NOT NULL DEFAULT 0,
    saved TEXT NOT NULL DEFAULT '{}' -- this person's rules and layers, JSON
);
CREATE TABLE IF NOT EXISTS sessions (
    token_hash TEXT PRIMARY KEY,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    expires REAL NOT NULL
);
CREATE TABLE IF NOT EXISTS app_settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS invites (
    token_hash TEXT PRIMARY KEY,     -- the invite itself is shown once and never stored
    expires REAL NOT NULL,
    made_by INTEGER                  -- the admin who made it; NULL from the command line
);
CREATE TABLE IF NOT EXISTS encounters (
    id INTEGER PRIMARY KEY,
    started REAL NOT NULL,
    ended REAL NOT NULL,
    a_id TEXT NOT NULL,
    b_id TEXT NOT NULL,
    detail TEXT NOT NULL             -- the encounter as JSON, as the page shows it
);
CREATE INDEX IF NOT EXISTS encounters_ended ON encounters (ended);
CREATE TABLE IF NOT EXISTS kept (    -- what the program wants back after a restart (the Go version only)
    key TEXT PRIMARY KEY,
    saved REAL NOT NULL,
    value BLOB NOT NULL
);
`

// Open opens the database at path, making its folder and its tables when they are missing.
// One connection is used for everything, so writes never meet each other inside this program;
// another program on the same file (the Python version) is waited for, up to five seconds.
func Open(path string) (*sql.DB, error) {
	if path != Memory {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, fmt.Errorf("store: %w", err)
		}
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("store: %w", err)
	}
	db.SetMaxOpenConns(1)
	for _, statement := range []string{"PRAGMA foreign_keys = ON", "PRAGMA busy_timeout = 5000", schema} {
		if _, err := db.Exec(statement); err != nil {
			db.Close()
			return nil, fmt.Errorf("store: %s: %w", path, err)
		}
	}
	return db, nil
}

// Kept is what the program wants back after a restart, by name: today the picture.
type Kept struct {
	db *sql.DB
}

// NewKept keeps things in db.
func NewKept(db *sql.DB) *Kept { return &Kept{db: db} }

// Put keeps value under key, in place of what was there, with the time it was saved.
func (k *Kept) Put(key string, saved float64, value []byte) error {
	_, err := k.db.Exec("INSERT INTO kept (key, saved, value) VALUES (?, ?, ?) "+
		"ON CONFLICT(key) DO UPDATE SET saved = excluded.saved, value = excluded.value", key, saved, value)
	if err != nil {
		return fmt.Errorf("store: keeping %s: %w", key, err)
	}
	return nil
}

// Get returns what is kept under key and when it was saved; found is false when there is nothing.
func (k *Kept) Get(key string) (value []byte, saved float64, found bool, err error) {
	err = k.db.QueryRow("SELECT value, saved FROM kept WHERE key = ?", key).Scan(&value, &saved)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, false, nil
	}
	if err != nil {
		return nil, 0, false, fmt.Errorf("store: reading %s: %w", key, err)
	}
	return value, saved, true, nil
}

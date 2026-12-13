package identity

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// SessionSeconds is how long a sign-in lasts.
const SessionSeconds = 30 * 24 * 3600

// User is one account.
type User struct {
	ID    int64
	Name  string
	Admin bool
}

// Accounts is the accounts, sessions, invites and settings in the database.
type Accounts struct {
	db     *sql.DB
	cost   int    // log2 of scrypt's N for new hashes
	nobody string // checked when the name is unknown, so both cases take as long
}

// New returns the accounts kept in db (from store.Open). cost is RecommendedCost outside tests.
func New(db *sql.DB, cost int) (*Accounts, error) {
	if cost < MinCost || cost > maxCost {
		return nil, fmt.Errorf("identity: a cost of %d is outside %d–%d", cost, MinCost, maxCost)
	}
	nobody, err := HashPassword("no such user", cost)
	if err != nil {
		return nil, err
	}
	return &Accounts{db: db, cost: cost, nobody: nobody}, nil
}

func isTaken(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

// inTransaction runs work in one transaction: all of it happens, or none.
func (a *Accounts) inTransaction(work func(tx *sql.Tx) error) error {
	tx, err := a.db.Begin()
	if err != nil {
		return fmt.Errorf("identity: %w", err)
	}
	if err := work(tx); err != nil {
		if undo := tx.Rollback(); undo != nil {
			return errors.Join(err, undo)
		}
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("identity: %w", err)
	}
	return nil
}

// ---- people ----

// Count is how many accounts exist. None means the page is open.
func (a *Accounts) Count() (int, error) {
	var count int
	if err := a.db.QueryRow("SELECT COUNT(*) FROM users").Scan(&count); err != nil {
		return 0, fmt.Errorf("identity: %w", err)
	}
	return count, nil
}

// Add makes an account. The error is one a person may be shown when the name or password is no good.
func (a *Accounts) Add(name, password string, admin bool) error {
	checked, err := CheckedName(name)
	if err != nil {
		return err
	}
	if err := checkPassword(password); err != nil {
		return err
	}
	stored, err := HashPassword(password, a.cost)
	if err != nil {
		return err
	}
	_, err = a.db.Exec("INSERT INTO users (name, password, admin) VALUES (?, ?, ?)", checked, stored, admin)
	if isTaken(err) {
		return fmt.Errorf("there is already an account called %s", checked)
	}
	if err != nil {
		return fmt.Errorf("identity: %w", err)
	}
	return nil
}

// SetPassword gives an account a new password and signs out everyone signed in as it.
// It answers false when there is no such account.
func (a *Accounts) SetPassword(name, password string) (bool, error) {
	if err := checkPassword(password); err != nil {
		return false, err
	}
	stored, err := HashPassword(password, a.cost)
	if err != nil {
		return false, err
	}
	found := false
	err = a.inTransaction(func(tx *sql.Tx) error {
		var id int64
		if err := tx.QueryRow("SELECT id FROM users WHERE name = ?", name).Scan(&id); errors.Is(err, sql.ErrNoRows) {
			return nil
		} else if err != nil {
			return err
		}
		found = true
		if _, err := tx.Exec("UPDATE users SET password = ? WHERE id = ?", stored, id); err != nil {
			return err
		}
		_, err := tx.Exec("DELETE FROM sessions WHERE user_id = ?", id)
		return err
	})
	return found && err == nil, err
}

// Has says whether an account with this name exists.
func (a *Accounts) Has(name string) (bool, error) {
	var one int
	err := a.db.QueryRow("SELECT 1 FROM users WHERE name = ?", name).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// Remove deletes an account, what it saved, and its unused invites: an invite must not outlive the
// admin who made it. It answers false when there was no such account.
func (a *Accounts) Remove(name string) (bool, error) {
	removed := false
	err := a.inTransaction(func(tx *sql.Tx) error {
		if _, err := tx.Exec("DELETE FROM invites WHERE made_by = (SELECT id FROM users WHERE name = ?)", name); err != nil {
			return err
		}
		result, err := tx.Exec("DELETE FROM users WHERE name = ?", name)
		if err != nil {
			return err
		}
		rows, err := result.RowsAffected()
		removed = rows > 0
		return err
	})
	return removed && err == nil, err
}

// People lists the accounts by name.
func (a *Accounts) People() ([]User, error) {
	rows, err := a.db.Query("SELECT id, name, admin FROM users ORDER BY name")
	if err != nil {
		return nil, fmt.Errorf("identity: %w", err)
	}
	defer rows.Close()
	people := []User{}
	for rows.Next() {
		var user User
		if err := rows.Scan(&user.ID, &user.Name, &user.Admin); err != nil {
			return nil, fmt.Errorf("identity: %w", err)
		}
		people = append(people, user)
	}
	return people, rows.Err()
}

// ---- sessions ----

// SignIn returns a new session token when the name and password are right, otherwise "".
// A password hashed more cheaply than today's cost is hashed again: it is known only now.
func (a *Accounts) SignIn(name, password string, now float64) (string, error) {
	var id int64
	stored := a.nobody
	err := a.db.QueryRow("SELECT id, password FROM users WHERE name = ?", name).Scan(&id, &stored)
	known := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("identity: %w", err)
	}
	if !PasswordMatches(password, stored) || !known {
		return "", nil
	}
	fresh := ""
	if IsOutdated(stored, a.cost) {
		if fresh, err = HashPassword(password, a.cost); err != nil {
			return "", err
		}
	}
	token := ""
	err = a.inTransaction(func(tx *sql.Tx) error {
		if fresh != "" {
			if _, err := tx.Exec("UPDATE users SET password = ? WHERE id = ?", fresh, id); err != nil {
				return err
			}
		}
		token, err = newSession(tx, id, now)
		return err
	})
	if err != nil {
		return "", err
	}
	return token, nil
}

// newSession makes a session inside a transaction and clears out the ones that have run out.
func newSession(tx *sql.Tx, userID int64, now float64) (string, error) {
	token, err := newToken()
	if err != nil {
		return "", err
	}
	if _, err := tx.Exec("DELETE FROM sessions WHERE expires < ?", now); err != nil {
		return "", err
	}
	_, err = tx.Exec("INSERT INTO sessions (token_hash, user_id, expires) VALUES (?, ?, ?)",
		tokenHash(token), userID, now+SessionSeconds)
	return token, err
}

// UserFor returns who a session token belongs to, or nil when it is unknown or has run out.
func (a *Accounts) UserFor(token string, now float64) (*User, error) {
	if token == "" {
		return nil, nil
	}
	var user User
	err := a.db.QueryRow("SELECT u.id, u.name, u.admin FROM sessions s JOIN users u ON u.id = s.user_id "+
		"WHERE s.token_hash = ? AND s.expires > ?", tokenHash(token), now).Scan(&user.ID, &user.Name, &user.Admin)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("identity: %w", err)
	}
	return &user, nil
}

// SignOut ends a session.
func (a *Accounts) SignOut(token string) error {
	if token == "" {
		return nil
	}
	if _, err := a.db.Exec("DELETE FROM sessions WHERE token_hash = ?", tokenHash(token)); err != nil {
		return fmt.Errorf("identity: %w", err)
	}
	return nil
}

// ---- what a person has saved ----

func readSaved(row *sql.Row) (map[string]json.RawMessage, error) {
	var text string
	if err := row.Scan(&text); errors.Is(err, sql.ErrNoRows) {
		return map[string]json.RawMessage{}, nil
	} else if err != nil {
		return nil, fmt.Errorf("identity: %w", err)
	}
	saved := map[string]json.RawMessage{}
	if err := json.Unmarshal([]byte(text), &saved); err != nil || saved == nil {
		return map[string]json.RawMessage{}, nil // unreadable: as if nothing was saved
	}
	return saved, nil
}

// Saved returns everything a person has saved: "rules", "layers", "tails", each as JSON.
func (a *Accounts) Saved(userID int64) (map[string]json.RawMessage, error) {
	return readSaved(a.db.QueryRow("SELECT saved FROM users WHERE id = ?", userID))
}

// Save keeps one thing for a person, leaving the rest of what they saved alone.
func (a *Accounts) Save(userID int64, key string, value any) error {
	text, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("identity: %w", err)
	}
	return a.inTransaction(func(tx *sql.Tx) error {
		saved, err := readSaved(tx.QueryRow("SELECT saved FROM users WHERE id = ?", userID))
		if err != nil {
			return err
		}
		saved[key] = text
		merged, err := json.Marshal(saved)
		if err != nil {
			return err
		}
		_, err = tx.Exec("UPDATE users SET saved = ? WHERE id = ?", string(merged), userID)
		return err
	})
}

// ---- settings for the whole installation ----

// AppSetting returns a setting, or false when it was never set.
func (a *Accounts) AppSetting(key string) (string, bool, error) {
	var value string
	err := a.db.QueryRow("SELECT value FROM app_settings WHERE key = ?", key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("identity: %w", err)
	}
	return value, true, nil
}

// SetAppSetting keeps a setting.
func (a *Accounts) SetAppSetting(key, value string) error {
	_, err := a.db.Exec("INSERT INTO app_settings (key, value) VALUES (?, ?) "+
		"ON CONFLICT(key) DO UPDATE SET value = excluded.value", key, value)
	if err != nil {
		return fmt.Errorf("identity: %w", err)
	}
	return nil
}

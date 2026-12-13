package identity

import (
	"database/sql"
	"fmt"
)

// Invites are how a friend gets an account without the command line (D37, D38).
const (
	// InviteSeconds is how long an invite is good for.
	InviteSeconds  = 7 * 24 * 3600
	maxOpenInvites = 50
)

// OpenInvite is an unused invite: when it runs out and who made it ("" means the command line).
type OpenInvite struct {
	Expires float64
	MadeBy  string
}

// Invite makes a new invite: good once, for a week. It is returned here and stored nowhere.
// madeBy is nil from the command line. The error is one a person may be shown when there are too many.
func (a *Accounts) Invite(now float64, madeBy *int64) (string, error) {
	token, err := newToken()
	if err != nil {
		return "", err
	}
	err = a.inTransaction(func(tx *sql.Tx) error {
		if _, err := tx.Exec("DELETE FROM invites WHERE expires < ?", now); err != nil {
			return err
		}
		var open int
		if err := tx.QueryRow("SELECT COUNT(*) FROM invites").Scan(&open); err != nil {
			return err
		}
		if open >= maxOpenInvites {
			return ErrTooManyInvites
		}
		_, err := tx.Exec("INSERT INTO invites (token_hash, expires, made_by) VALUES (?, ?, ?)",
			tokenHash(token), now+InviteSeconds, madeBy)
		return err
	})
	if err != nil {
		return "", err
	}
	return token, nil
}

// ErrTooManyInvites is shown when no more invites can be made for now.
var ErrTooManyInvites = fmt.Errorf("there are already %d unused invites; they run out after a week", maxOpenInvites)

// InviteOpen says whether an invite can still be used.
func (a *Accounts) InviteOpen(token string, now float64) (bool, error) {
	var one int
	err := a.db.QueryRow("SELECT 1 FROM invites WHERE token_hash = ? AND expires > ?", tokenHash(token), now).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("identity: %w", err)
	}
	return true, nil
}

// Join uses an invite to make an ordinary account and signs it in: it returns the session token.
// ErrInviteGone if the invite is no good; ErrBadName, ErrBadPassword or ErrNameUnusable if those are.
func (a *Accounts) Join(token, name, password string, now float64) (string, error) {
	// Before the costly hashing, so a guessed invite and a taken name cost nothing.
	if open, err := a.InviteOpen(token, now); err != nil {
		return "", err
	} else if !open {
		return "", ErrInviteGone
	}
	checked, err := CheckedName(name)
	if err != nil {
		return "", err
	}
	if err := checkPassword(password); err != nil {
		return "", err
	}
	if taken, err := a.Has(checked); err != nil {
		return "", err
	} else if taken {
		return "", ErrNameUnusable
	}
	stored, err := HashPassword(password, a.cost)
	if err != nil {
		return "", err
	}
	session := ""
	err = a.inTransaction(func(tx *sql.Tx) error { // the invite is spent only if the account is made
		spent, err := tx.Exec("DELETE FROM invites WHERE token_hash = ? AND expires > ?", tokenHash(token), now)
		if err != nil {
			return err
		}
		if rows, err := spent.RowsAffected(); err != nil {
			return err
		} else if rows != 1 {
			return ErrInviteGone
		}
		made, err := tx.Exec("INSERT INTO users (name, password, admin) VALUES (?, ?, 0)", checked, stored)
		if isTaken(err) { // taken between the check above and here
			return ErrNameUnusable
		}
		if err != nil {
			return err
		}
		id, err := made.LastInsertId()
		if err != nil {
			return err
		}
		session, err = newSession(tx, id, now)
		return err
	})
	if err != nil {
		return "", err
	}
	return session, nil
}

// OpenInvites lists the unused invites, the one that runs out first at the top.
func (a *Accounts) OpenInvites(now float64) ([]OpenInvite, error) {
	rows, err := a.db.Query("SELECT i.expires, u.name FROM invites i LEFT JOIN users u ON u.id = i.made_by "+
		"WHERE i.expires > ? ORDER BY i.expires", now)
	if err != nil {
		return nil, fmt.Errorf("identity: %w", err)
	}
	defer rows.Close()
	found := []OpenInvite{}
	for rows.Next() {
		var invite OpenInvite
		var maker sql.NullString
		if err := rows.Scan(&invite.Expires, &maker); err != nil {
			return nil, fmt.Errorf("identity: %w", err)
		}
		invite.MadeBy = maker.String
		found = append(found, invite)
	}
	return found, rows.Err()
}

// RevokeInvites makes every unused invite worthless. It returns how many there were.
func (a *Accounts) RevokeInvites() (int64, error) {
	result, err := a.db.Exec("DELETE FROM invites")
	if err != nil {
		return 0, fmt.Errorf("identity: %w", err)
	}
	return result.RowsAffected()
}

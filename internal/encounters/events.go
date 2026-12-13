package encounters

import (
	"database/sql"
	"encoding/json"
	"fmt"
)

const (
	// RecentShown is how many ended encounters the page lists.
	RecentShown = 30
	mostRecent  = 200
)

// Events keeps the encounters that have ended, in the encounters table of the database (made by
// store.Open). The rows are the Python version's: either version reads what the other wrote.
type Events struct {
	db *sql.DB
}

// NewEvents keeps them in db.
func NewEvents(db *sql.DB) *Events { return &Events{db: db} }

// Add keeps an ended encounter, as the page shows it.
func (e *Events) Add(encounter Encounter) error {
	detail, err := json.Marshal(encounter.Shown())
	if err != nil {
		return fmt.Errorf("encounters: %w", err)
	}
	_, err = e.db.Exec("INSERT INTO encounters (started, ended, a_id, b_id, detail) VALUES (?, ?, ?, ?, ?)",
		encounter.Started, encounter.Last, encounter.A.ID, encounter.B.ID, string(detail))
	if err != nil {
		return fmt.Errorf("encounters: %w", err)
	}
	return nil
}

// Recent returns the encounters that ended last, the latest first: at least 1, at most 200.
func (e *Events) Recent(limit int) ([]Shown, error) {
	rows, err := e.db.Query("SELECT detail FROM encounters ORDER BY ended DESC LIMIT ?", max(1, min(limit, mostRecent)))
	if err != nil {
		return nil, fmt.Errorf("encounters: %w", err)
	}
	defer rows.Close()
	recent := []Shown{}
	for rows.Next() {
		var detail string
		if err := rows.Scan(&detail); err != nil {
			return nil, fmt.Errorf("encounters: %w", err)
		}
		var shown Shown
		if err := json.Unmarshal([]byte(detail), &shown); err != nil {
			return nil, fmt.Errorf("encounters: a kept encounter cannot be read: %w", err)
		}
		recent = append(recent, shown)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("encounters: %w", err)
	}
	return recent, nil
}

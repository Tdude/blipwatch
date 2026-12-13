package rules

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
)

// Store is the current rules, saved to a JSON file on every change (the same file as the Python
// version's). A missing or broken file means the defaults. Safe to use from several goroutines.
type Store struct {
	path  string
	mu    sync.Mutex
	rules Set
}

// Open reads the rules from path. logf is told when the file is there but cannot be used.
func Open(path string, logf func(format string, args ...any)) *Store {
	return &Store{path: path, rules: load(path, logf)}
}

func load(path string, logf func(format string, args ...any)) Set {
	text, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Defaults()
	}
	if err == nil {
		var set Set
		if set, err = Parse(text); err == nil {
			return set
		}
	}
	logf("%s: unreadable rules, using the defaults (%v)", path, err)
	return Defaults()
}

// Get returns the rules in force. The caller gets its own list.
func (s *Store) Get() Set {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Set{Rules: slices.Clone(s.rules.Rules)}
}

// Replace saves the rules and puts them in force. On failure the old ones stay, in force and on disk.
func (s *Store) Replace(set Set) error {
	text, err := json.MarshalIndent(Set{Rules: slices.Clone(set.Rules)}, "", "  ")
	if err != nil {
		return fmt.Errorf("saving the rules: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return fmt.Errorf("saving the rules: %w", err)
	}
	temporary := s.path + ".tmp"
	if err := os.WriteFile(temporary, text, 0o644); err != nil {
		return fmt.Errorf("saving the rules: %w", err)
	}
	if err := os.Rename(temporary, s.path); err != nil { // never leaves a half-written file
		return fmt.Errorf("saving the rules: %w", err)
	}
	s.rules = Set{Rules: slices.Clone(set.Rules)}
	return nil
}

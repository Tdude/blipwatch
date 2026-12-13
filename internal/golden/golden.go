// Package golden reads the fixed input and the answers the Python version gave for it
// (testdata/golden, written by scripts/record_answers.py). The Go version must give the
// same answers for the same input (docs/DECISIONS.md D39, D42).
package golden

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

// Kinds of input line, as the recorder writes them.
const (
	Location = "location"
	Metadata = "metadata"
)

// Record is one line of input: when it was received, what kind it is, which vessel, and the payload as sent.
type Record struct {
	Received float64         `json:"r"`
	Kind     string          `json:"k"`
	MMSI     *int64          `json:"m"`
	Data     json.RawMessage `json:"d"`
}

// Dir is the folder with the recorded files, found from this source file so tests work from any package.
func Dir() (string, error) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		return "", fmt.Errorf("golden: cannot tell where the source lives")
	}
	return filepath.Join(filepath.Dir(file), "..", "..", "testdata", "golden"), nil
}

// Input returns every line of input.jsonl, in the order received.
func Input() ([]Record, error) {
	dir, err := Dir()
	if err != nil {
		return nil, err
	}
	file, err := os.Open(filepath.Join(dir, "input.jsonl"))
	if err != nil {
		return nil, fmt.Errorf("golden: %w", err)
	}
	defer file.Close()

	var records []Record
	scanner := bufio.NewScanner(file)
	for line := 1; scanner.Scan(); line++ {
		var record Record
		if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
			return nil, fmt.Errorf("golden: input.jsonl line %d: %w", line, err)
		}
		records = append(records, record)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("golden: reading input.jsonl: %w", err)
	}
	return records, nil
}

// Answer decodes one recorded answer (for example "blips") into into.
func Answer(name string, into any) error {
	dir, err := Dir()
	if err != nil {
		return err
	}
	text, err := os.ReadFile(filepath.Join(dir, name+".json"))
	if err != nil {
		return fmt.Errorf("golden: %w", err)
	}
	if err := json.Unmarshal(text, into); err != nil {
		return fmt.Errorf("golden: %s.json: %w", name, err)
	}
	return nil
}

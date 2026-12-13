// Package recording reads what `blipwatch record` (and the Python blipwatch-record) writes: one
// gzip file per hour, ais-YYYYMMDDTHH.jsonl.gz, one JSON line per message.
package recording

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Kinds of line. Connection lines are written by the recorder itself: its own connects and disconnects.
const (
	Location   = "location"
	Metadata   = "metadata"
	Status     = "status"
	Connection = "_conn"

	pattern     = "ais-*.jsonl.gz"
	kindKey     = `"k":"` // how both recorders write the kind: compact, and a quote inside a text is written \"
	longestLine = 4 << 20
)

// Record is one line: when it was received (r), what kind it is (k), which vessel (m), and the
// payload as sent (d), with numbers kept as json.Number.
type Record struct {
	Received any            `json:"r"`
	Kind     any            `json:"k"`
	MMSI     any            `json:"m"`
	Data     map[string]any `json:"d"`
}

// Integer reads a whole number written without a decimal point: what Python's json calls an int.
func Integer(value any) (int64, bool) {
	number, isNumber := value.(json.Number)
	if !isNumber || strings.ContainsAny(string(number), ".eE") {
		return 0, false
	}
	whole, err := number.Int64()
	return whole, err == nil
}

// Files lists a recording's files, oldest first.
func Files(directory string) ([]string, error) {
	files, err := filepath.Glob(filepath.Join(directory, pattern))
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("no %s files in %s", pattern, directory)
	}
	slices.Sort(files)
	return files, nil
}

// ReadKinds is Read for lines of the given kinds only. Lines of other kinds are passed over without
// being taken apart, which is most of the work: a pass that wants the names and types reads one
// line in twenty.
func ReadKinds(files []string, kinds []string, each func(Record), warn func(format string, args ...any)) {
	marks := make([][]byte, len(kinds))
	for at, kind := range kinds {
		marks[at] = []byte(kindKey + kind + `"`)
	}
	wanted := func(line []byte) bool {
		if !bytes.Contains(line, []byte(kindKey)) {
			return true // not written the compact way: take it apart and see
		}
		for _, mark := range marks {
			if bytes.Contains(line, mark) {
				return true
			}
		}
		return false
	}
	for _, path := range files {
		err := readFile(path, wanted, func(record Record) {
			if kind, isText := record.Kind.(string); isText && slices.Contains(kinds, kind) {
				each(record)
			}
		})
		if err != nil {
			warn("%s: stopped reading early (%v)", filepath.Base(path), err)
		}
	}
}

// Read gives every record of the files to each, in file order. A line that cannot be read is
// skipped, and so is the rest of a file that was cut short (a crash, or an hour still being
// written); warn is told about the latter.
func Read(files []string, each func(Record), warn func(format string, args ...any)) {
	for _, path := range files {
		if err := readFile(path, nil, each); err != nil {
			warn("%s: stopped reading early (%v)", filepath.Base(path), err)
		}
	}
}

// readFile takes apart every line that wanted lets through; nil lets every line through.
func readFile(path string, wanted func(line []byte) bool, each func(Record)) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	unpacked, err := gzip.NewReader(file)
	if err != nil {
		return err
	}
	defer unpacked.Close()
	lines := bufio.NewReaderSize(unpacked, 64<<10)
	for {
		line, err := lines.ReadBytes('\n')
		if len(line) > 0 && len(line) <= longestLine && (wanted == nil || wanted(line)) {
			decoder := json.NewDecoder(bytes.NewReader(line))
			decoder.UseNumber()
			var record Record
			if decoder.Decode(&record) == nil {
				each(record)
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

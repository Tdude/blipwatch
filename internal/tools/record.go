package tools

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/Tdude/blipwatch/internal/feeds/digitraffic"
	"github.com/Tdude/blipwatch/internal/picture"
	"github.com/Tdude/blipwatch/internal/recording"
)

const (
	flushSeconds = 10.0
	reportEvery  = 10 * time.Minute
	hourLayout   = "20060102T15"
)

// HourFile is the file of the UTC hour a moment falls in.
func HourFile(directory string, when float64) string {
	return filepath.Join(directory, "ais-"+time.Unix(int64(when), 0).UTC().Format(hourLayout)+".jsonl.gz")
}

// hourlyWriter appends lines to the file of the current UTC hour and flushes every few seconds.
// Appending to an hour that already has a file adds to it, so a recorder can be stopped and started.
type hourlyWriter struct {
	directory string

	mu      sync.Mutex
	path    string
	file    *os.File
	packed  *gzip.Writer
	flushed float64
	lines   int
	failed  error // the first failure; nothing is written after it
}

func (w *hourlyWriter) write(line []byte, when float64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.failed != nil {
		return
	}
	if path := HourFile(w.directory, when); path != w.path {
		if w.failed = w.closeFile(); w.failed != nil {
			return
		}
		file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			w.failed = err
			return
		}
		w.path, w.file, w.packed = path, file, gzip.NewWriter(file)
	}
	if _, err := w.packed.Write(append(line, '\n')); err != nil {
		w.failed = err
		return
	}
	w.lines++
	if when-w.flushed >= flushSeconds {
		w.failed, w.flushed = w.packed.Flush(), when
	}
}

// closeFile needs the lock held.
func (w *hourlyWriter) closeFile() error {
	if w.file == nil {
		return nil
	}
	err := w.packed.Close()
	if closeErr := w.file.Close(); err == nil {
		err = closeErr
	}
	w.file, w.packed, w.path = nil, nil, ""
	return err
}

func (w *hourlyWriter) close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.closeFile(); w.failed == nil {
		w.failed = err
	}
	return w.failed
}

// RecordLine is one compact JSON line: r = our receive time, k = kind, m = the vessel or null,
// d = the payload as sent. ok is false when the payload is not a JSON object.
func RecordLine(received float64, kind string, mmsi *int64, payload []byte) (line []byte, ok bool) {
	var data map[string]json.RawMessage
	var compact bytes.Buffer
	if json.Unmarshal(payload, &data) != nil || data == nil || json.Compact(&compact, payload) != nil {
		return nil, false
	}
	vessel := "null"
	if mmsi != nil {
		vessel = strconv.FormatInt(*mmsi, 10)
	}
	head := fmt.Sprintf(`{"r":%s,"k":"%s","m":%s,"d":`, decimal(picture.Rounded(received, 3)), kind, vessel)
	return append(append([]byte(head), compact.Bytes()...), '}'), true
}

// MessageLine is the line for one message of the stream; ok is false when the topic or the payload
// is not what is expected.
func MessageLine(received float64, topic string, payload []byte) (line []byte, ok bool) {
	mmsi, kind, hasVessel, known := digitraffic.ParseTopic(topic)
	if !known {
		return nil, false
	}
	if !hasVessel {
		return RecordLine(received, kind, nil, payload)
	}
	return RecordLine(received, kind, &mmsi, payload)
}

// Recorder is what Record needs from the world; tests give it their own.
type Recorder struct {
	Directory string
	Hours     float64
	User      string // sent to the feed as Digitraffic-User
	Clock     func() float64
	Said      io.Writer // progress, one line at a time
	// Listen connects to the feed. nil: digitraffic.Listen.
	Listen func(digitraffic.Listener, string, func(string, ...any)) (func(), error)
}

// Record writes the live feed to hourly files until the hours are up or ctx ends. The recorder's own
// connects and disconnects are written into the recording too, so a hole in the data can later be
// told apart from a ship that went silent. It returns how many messages were written and skipped.
func (r Recorder) Record(ctx context.Context) (written, skipped int, err error) {
	if err := os.MkdirAll(r.Directory, 0o755); err != nil {
		return 0, 0, err
	}
	writer := &hourlyWriter{directory: r.Directory}
	var counts sync.Mutex
	say := func(format string, args ...any) {
		fmt.Fprintf(r.Said, time.Now().Format("15:04:05")+" "+format+"\n", args...)
	}
	event := func(name, detail string) {
		note, _ := json.Marshal(map[string]string{"event": name, "detail": detail})
		now := r.Clock()
		if line, ok := RecordLine(now, recording.Connection, nil, note); ok {
			writer.write(line, now)
		}
		say("%s: %s", name, detail)
	}
	listen := r.Listen
	if listen == nil {
		listen = digitraffic.Listen
	}
	stop, err := listen(digitraffic.Listener{
		Connected: func() { event("connect", "Success") },
		Lost:      func(err error) { event("disconnect", err.Error()) },
		Message: func(topic string, payload []byte) {
			now := r.Clock()
			line, ok := MessageLine(now, topic, payload)
			counts.Lock()
			if ok {
				written++
			} else {
				skipped++
			}
			counts.Unlock()
			if ok {
				writer.write(line, now)
			}
		},
	}, r.User, func(string, ...any) {})
	if err != nil {
		return 0, 0, err
	}
	deadline, report := time.NewTimer(time.Duration(r.Hours*float64(time.Hour))), time.NewTicker(reportEvery)
	defer deadline.Stop()
	defer report.Stop()
	for running := true; running; {
		select {
		case <-ctx.Done():
			say("stopping")
			running = false
		case <-deadline.C:
			running = false
		case <-report.C:
			counts.Lock()
			say("recorded %d messages, skipped %d", written, skipped)
			counts.Unlock()
		}
	}
	stop()
	err = writer.close()
	counts.Lock()
	defer counts.Unlock()
	return written, skipped, err
}

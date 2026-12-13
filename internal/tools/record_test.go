package tools

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Tdude/blipwatch/internal/feeds/digitraffic"
	"github.com/Tdude/blipwatch/internal/recording"
)

func TestLinesAreCompactAndRefuseWhatIsNotExpected(t *testing.T) {
	line, ok := MessageLine(1000.12345, "vessels-v2/230151360/location", []byte(`{ "lat": 60.1, "lon": 25.0,  "name": "ÅBO" }`))
	if !ok || string(line) != `{"r":1000.123,"k":"location","m":230151360,"d":{"lat":60.1,"lon":25.0,"name":"ÅBO"}}` {
		t.Errorf("%s", line)
	}
	if line, _ := MessageLine(1000, "vessels-v2/status", []byte(`{"status":"CONNECTED"}`)); string(line) != `{"r":1000.0,"k":"status","m":null,"d":{"status":"CONNECTED"}}` {
		t.Errorf("%s", line)
	}
	for topic, payload := range map[string]string{"other/1/location": `{}`, "vessels-v2/1/location": `[1]`, "vessels-v2/2/location": `nonsense`,
		"vessels-v2/3/location": `null`, "vessels-v2/x/metadata": `{}`} {
		if _, ok := MessageLine(1000, topic, []byte(payload)); ok {
			t.Errorf("%s %s was written", topic, payload)
		}
	}
	if HourFile("raw", 1797071485) != "raw/ais-20261212T10.jsonl.gz" {
		t.Error(HourFile("raw", 1797071485))
	}
}

func TestRecordingWritesHourFilesWithItsOwnConnectsAndCanBeResumed(t *testing.T) {
	dir, now := t.TempDir(), 3590.0
	var said bytes.Buffer
	session := func(send func(digitraffic.Listener)) (int, int) {
		ctx, stop := context.WithCancel(context.Background())
		recorder := Recorder{Directory: dir, Hours: 1, Clock: func() float64 { return now }, Said: &said,
			Listen: func(listener digitraffic.Listener, user string, logf func(string, ...any)) (func(), error) {
				send(listener)
				stop()
				return func() {}, nil
			}}
		written, skipped, err := recorder.Record(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return written, skipped
	}
	written, skipped := session(func(l digitraffic.Listener) {
		l.Connected()
		l.Message("vessels-v2/1/metadata", []byte(`{"name":"CARGO","type":70}`))
		l.Message("vessels-v2/1/location", []byte(`{"lat":60.1,"lon":25.3,"time":3589}`))
		l.Message("vessels-v2/1/location", []byte(`broken`))
		now = 3605 // the next hour
		l.Message("vessels-v2/1/location", []byte(`{"lat":60.1,"lon":25.31,"time":3604}`))
		l.Lost(errors.New("pingresp not received"))
	})
	if written != 3 || skipped != 1 {
		t.Errorf("written %d, skipped %d", written, skipped)
	}
	session(func(l digitraffic.Listener) { // started again in the same hour: the file is added to
		l.Message("vessels-v2/1/location", []byte(`{"lat":60.1,"lon":25.32,"time":3606}`))
	})
	files, err := recording.Files(dir)
	if err != nil || len(files) != 2 {
		t.Fatalf("files %v %v", files, err)
	}
	kinds := []string{}
	recording.Read(files, func(record recording.Record) { kinds = append(kinds, record.Kind.(string)) }, t.Errorf)
	if strings.Join(kinds, " ") != "_conn metadata location location _conn location" {
		t.Errorf("read back: %v", kinds)
	}
	summary := NewSummary()
	recording.Read(files, summary.Add, t.Errorf)
	if !strings.Contains(summary.Report(), "1 disconnects") || !strings.Contains(said.String(), "disconnect: pingresp not received") {
		t.Errorf("%s\n%s", summary.Report(), said.String())
	}
	failing := Recorder{Directory: dir, Hours: 1, Clock: func() float64 { return now }, Said: &said,
		Listen: func(digitraffic.Listener, string, func(string, ...any)) (func(), error) {
			return nil, errors.New("no network")
		}}
	if _, _, err := failing.Record(context.Background()); err == nil {
		t.Error("a feed that cannot be reached was not reported")
	}
}

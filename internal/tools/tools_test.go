package tools

import (
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Tdude/blipwatch/internal/flow"
	"github.com/Tdude/blipwatch/internal/recording"
)

// hour writes one hour file of a recording. cut leaves the gzip stream unfinished, as a crash does.
func hour(t *testing.T, dir, name string, cut bool, lines ...string) {
	t.Helper()
	var packed bytes.Buffer
	writer := gzip.NewWriter(&packed)
	writer.Write([]byte(strings.Join(lines, "\n") + "\n"))
	if cut {
		writer.Flush()
	} else {
		writer.Close()
	}
	if err := os.WriteFile(filepath.Join(dir, name), packed.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

func sample(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	hour(t, dir, "ais-20261211T10.jsonl.gz", false,
		`{"r":1000.0,"k":"_conn","m":null,"d":{"event":"connect","detail":"Success"}}`,
		`{"r":1001.5,"k":"metadata","m":1,"d":{"name":"CARGO","type":70}}`,
		`{"r":1002,"k":"metadata","m":2,"d":{"name":"GREY","type":35}}`,
		`{"r":1003,"k":"location","m":1,"d":{"lat":60.1,"lon":25.3,"sog":10.0,"cog":90,"time":1000}}`,
		`{"r":1004,"k":"location","m":3,"d":{"lat":60.1,"lon":25.3,"sog":10.0,"cog":90,"time":1000}}`,
		`not json at all`,
		`{"r":1013,"k":"location","m":1,"d":{"lat":60.1,"lon":25.31,"sog":10.0,"cog":90,"time":1010}}`,
		`{"r":1014,"k":"location","m":2,"d":{"lat":91,"lon":181,"time":1012}}`,
		`{"r":1015,"k":"status","m":null,"d":{"status":"CONNECTED"}}`)
	hour(t, dir, "ais-20261211T11.jsonl.gz", true,
		`{"r":1200,"k":"_conn","m":null,"d":{"event":"disconnect","detail":"lost"}}`,
		`{"r":1300,"k":"location","m":1,"d":{"lat":59.99,"lon":-0.1,"sog":10.0,"cog":90,"time":1290}}`)
	os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("not a recording"), 0o600)
	return dir
}

func TestSummaryCountsWhatARecordingHolds(t *testing.T) {
	var said bytes.Buffer
	warned, grid := 0, filepath.Join(t.TempDir(), "grid.csv")
	if err := Summarise(sample(t), grid, &said, func(string, ...any) { warned++ }); err != nil {
		t.Fatal(err)
	}
	want := `period (UTC):      1970-01-01 00:16:40 to 1970-01-01 00:21:40 (0.08 h)
messages:          {'_conn': 2, 'metadata': 2, 'location': 5, 'status': 1}
positions/hour:    60 (projected 1,440 per day)
vessels seen:      3 with positions, 2 with a ship type
invalid positions: 1
feed delay:        median 3 s between AIS time and receipt
own outages:       2 longer than 60 s, 1 disconnects
  offline 1970-01-01 00:16:55 to 1970-01-01 00:20:00 (3.1 min)
  offline 1970-01-01 00:20:00 to 1970-01-01 00:21:40 (1.7 min)
area:              lat 59.75 to 60.25, lon -0.25 to 25.5 (2 cells of 0.25 degrees)
time between a vessel's positions: <=15s 50.0%, <=60s 0.0%, <=180s 0.0%, <=600s 50.0%, <=3600s 0.0%, >3600s 0.0%
ship types (tens): 30: 1, 70: 1
`
	if said.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", said.String(), want)
	}
	if text, _ := os.ReadFile(grid); string(text) != "lat,lon,positions,vessels\r\n59.75,-0.25,1,1\r\n60.0,25.25,3,2\r\n" {
		t.Errorf("grid: %q", text)
	}
	if warned != 1 {
		t.Errorf("%d warnings for one file that was cut short", warned)
	}
	if NewSummary().Report() != "no records" || Summarise(t.TempDir(), "", &said, t.Logf) == nil {
		t.Error("an empty recording")
	}
}

func TestFlowIsBuiltFromARecordingWithoutUnknownAndMilitaryShips(t *testing.T) {
	var said bytes.Buffer
	dir, out := sample(t), filepath.Join(t.TempDir(), "flow.json")
	if err := Flow(dir, out, false, &said, func(string, ...any) {}); err != nil {
		t.Fatal(err)
	}
	if said.String() != "3 positions over 0.1 h -> 2 lane cells, 0 waiting cells in "+out+"\n" {
		t.Errorf("said %q", said.String())
	}
	if loaded := flow.Load(out, t.Logf); loaded.Positions() != 3 { // ship 3 has no known type, ship 2 is military
		t.Errorf("%d positions in the saved file", loaded.Positions())
	}
	files, _ := recording.Files(dir)
	if len(files) != 2 || !strings.HasSuffix(files[0], "T10.jsonl.gz") {
		t.Errorf("files: %v", files)
	}
	if Flow(t.TempDir(), out, false, &said, t.Logf) == nil {
		t.Error("an empty folder made a flow file")
	}
}

func TestThousandsAndWholeNumbers(t *testing.T) {
	for n, want := range map[int64]string{0: "0", 999: "999", 1000: "1,000", 1234567: "1,234,567", -1234: "-1,234"} {
		if got := Thousands(n); got != want {
			t.Errorf("%d: %s", n, got)
		}
	}
}

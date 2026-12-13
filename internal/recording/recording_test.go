package recording

import (
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, dir, name string, lines ...string) {
	t.Helper()
	var packed bytes.Buffer
	writer := gzip.NewWriter(&packed)
	writer.Write([]byte(strings.Join(lines, "\n")))
	writer.Close()
	if err := os.WriteFile(filepath.Join(dir, name), packed.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestOnlyTheKindsAskedForAreRead(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "ais-20261211T11.jsonl.gz", `{"r":3,"k":"location","m":2,"d":{"lat":60.5}}`)
	write(t, dir, "ais-20261211T10.jsonl.gz",
		`{"r":1,"k":"metadata","m":1,"d":{"name":"A \"k\":\"location\" B","type":70}}`, // a name that looks like a kind
		`{"r":2,"k":"location","m":1,"d":{"lat":60.1}}`,
		`{ "r": 2.5, "k": "location", "m": 1, "d": {"lat": 60.2} }`, // not written the compact way
		`{"r":2.7,"k":"status","m":null,"d":{}}`,
		`broken "k":"location"`)
	files, err := Files(dir)
	if err != nil || len(files) != 2 {
		t.Fatal(files, err)
	}
	seen := func(kinds ...string) string {
		got := []string{}
		ReadKinds(files, kinds, func(r Record) { got = append(got, string(r.Received.(interface{ String() string }).String())) }, t.Errorf)
		return strings.Join(got, " ")
	}
	if got := seen(Location); got != "2 2.5 3" {
		t.Errorf("locations: %q", got)
	}
	if got := seen(Metadata); got != "1" {
		t.Errorf("metadata: %q", got)
	}
	if got := seen(Metadata, Status); got != "1 2.7" {
		t.Errorf("two kinds: %q", got)
	}
	all := 0
	Read(files, func(Record) { all++ }, t.Errorf)
	if all != 5 {
		t.Errorf("%d records in all", all)
	}
	if whole, ok := Integer(seenNumber(t, files)); !ok || whole != 1 {
		t.Error("a whole number")
	}
	if _, err := Files(t.TempDir()); err == nil {
		t.Error("an empty folder has a recording")
	}
}

func seenNumber(t *testing.T, files []string) any {
	t.Helper()
	var first any
	ReadKinds(files, []string{Metadata}, func(r Record) { first = r.MMSI }, t.Errorf)
	return first
}

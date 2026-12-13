package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Tdude/blipwatch/internal/reader"
)

// fleet is a recording of ships of every sort the cases need, all heard at the end.
func fleet(t *testing.T) string {
	t.Helper()
	lines := []string{}
	add := func(mmsi int, kind int, lat float64, sog float64, nav int) {
		lines = append(lines, fmt.Sprintf(`{"r":1,"k":"metadata","m":%d,"d":{"name":"SHIP %d","type":%d}}`, mmsi, mmsi, kind))
		for _, when := range []int{9000, 9960} {
			lines = append(lines, fmt.Sprintf(`{"r":%d,"k":"location","m":%d,"d":{"lat":%f,"lon":20.5,"sog":%.1f,"cog":90,"navStat":%d,"time":%d}}`,
				when, mmsi, lat, sog, nav, when))
		}
	}
	for n := range 12 {
		add(100+n, 70, 58.9+float64(n)*0.01, 12, 0) // cargo ships under way
	}
	for n := range 4 {
		add(200+n, 70, 59.5+float64(n)*0.01, 0, 5) // moored
		add(300+n, 50, 59.8+float64(n)*0.01, 8, 0) // pilots
	}
	add(400, 35, 60.5, 12, 0) // military: not in the picture
	lines = append(lines, `{"r":9990,"k":"location","m":100,"d":{"lat":58.9,"lon":20.5,"sog":70.0,"cog":90,"navStat":0,"time":10000}}`)
	dir := t.TempDir()
	hour(t, dir, "ais-19700101T02.jsonl.gz", false, lines...)
	return dir
}

type verdictChat struct{ asked int }

func (c *verdictChat) Name() string { return "always-routine" }

func (c *verdictChat) Complete(ctx context.Context, messages []reader.Message) (string, error) {
	c.asked++
	if !strings.Contains(messages[0].Content, `Start with one line, "Verdict: "`) {
		return "", fmt.Errorf("the model was not asked for a verdict")
	}
	if c.asked == 1 {
		return "<think>hm</think>No idea.", nil
	}
	return "Verdict: routine\n\nAll is well.", nil
}

func TestBenchCountsFlagsMakesCasesAndScoresAModel(t *testing.T) {
	var said bytes.Buffer
	chat, out := &verdictChat{}, t.TempDir()
	bench := Bench{Directory: fleet(t), Models: []string{"always:routine"}, PerKind: 2, Seed: 7, Out: out, Said: &said, Warn: t.Errorf,
		Facts: reader.Facts{CoastKm: func(lat, lon float64) float64 { return 15 }}, Chat: func(string) reader.Chat { return chat }}
	if err := bench.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	text := said.String()
	for _, part := range []string{"20 ships at the end of the recording",
		"rule                     flagged   share  moored  anchored  under way",
		"faster than 110 km/h           1    5.0%       0         0          1",
		"silent for 15 min              0    0.0%       0         0          0",
		"10 test cases: 2 impossible speed, 2 silent at a berth or anchorage, 2 nothing odd (my granny), 2 pilot boat alongside, 2 two cargo ships together far out",
		"always answering 'routine' would be right in 6/10; the app's own rules agree with 10/10",
		"always:routine: 6/10 right, 0/8 dull cases called 'look', 2/2 odd cases missed, 1 without a verdict, median 0 s",
		"    two cargo ships together far out          0/2   (right answer: look)"} {
		if !strings.Contains(text, part) {
			t.Errorf("missing %q in:\n%s", part, text)
		}
	}
	saved, _ := filepath.Glob(filepath.Join(out, "reader-always_routine-*.json"))
	if len(saved) != 1 {
		t.Fatalf("saved: %v", saved)
	}
	var file struct {
		Model   string
		Score   Score
		Results []Result
	}
	raw, _ := os.ReadFile(saved[0])
	if err := json.Unmarshal(raw, &file); err != nil || file.Score.Right != 6 || len(file.Results) != 10 || file.Results[0].Verdict != nil ||
		file.Results[0].Answer != "No idea." {
		t.Errorf("%v %+v", err, file.Score)
	}
	again := Bench{Directory: bench.Directory, PerKind: 2, Seed: 7, Out: out, Said: &bytes.Buffer{}, Warn: t.Errorf, Facts: bench.Facts}
	if again.Run(context.Background()) != nil || chat.asked != 10 {
		t.Error("without models nothing is asked")
	}
	if (Bench{Directory: t.TempDir(), Said: &said, Warn: t.Logf}).Run(context.Background()) == nil {
		t.Error("an empty folder was benchmarked")
	}
}

func TestTheSameSeedGivesTheSameCases(t *testing.T) {
	files := []string{filepath.Join(fleet(t), "ais-19700101T02.jsonl.gz")}
	shown, grid, now := Replay(files, t.Errorf)
	facts := reader.Facts{CoastKm: func(lat, lon float64) float64 { return 15 }, Flow: grid}
	first, second, other := MakeCases(shown.Snapshot(now), facts, now, 3, 1), MakeCases(shown.Snapshot(now), facts, now, 3, 1),
		MakeCases(shown.Snapshot(now), facts, now, 3, 2)
	same := func(a, b []Case) bool {
		x, _ := json.Marshal(a)
		y, _ := json.Marshal(b)
		return string(x) == string(y)
	}
	if now != 10000 || !same(first, second) || same(first, other) {
		t.Errorf("now %v, same seed same cases: %v, other seed other cases: %v", now, same(first, second), !same(first, other))
	}
}

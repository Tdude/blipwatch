package adsb

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Tdude/blipwatch/internal/picture"
	"github.com/Tdude/blipwatch/internal/region"
	"github.com/Tdude/blipwatch/internal/rules"
)

const sample = `{"hex": "4AC9E1", "flight": "SAS4040 ", "r": "LN-SAE", "t": "A20N", "category": "A3", "lat": 59.6,
	"lon": 17.9, "alt_baro": 9000, "gs": 271.1, "track": 190.3, "seen_pos": 2.0}`

// ac is the sample aircraft with some fields changed (nil removes one), decoded as the feed's answers are.
func ac(t *testing.T, changes map[string]any) any {
	t.Helper()
	var fields map[string]any
	if err := json.Unmarshal([]byte(sample), &fields); err != nil {
		t.Fatal(err)
	}
	maps.Copy(fields, changes)
	text, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(bytes.NewReader(text))
	decoder.UseNumber()
	var decoded any
	if err := decoder.Decode(&decoded); err != nil {
		t.Fatal(err)
	}
	return decoded
}

func TestParseAircraftUnitsAndNames(t *testing.T) {
	blip, ok := ParseAircraft(ac(t, nil), 1000, false)
	if !ok || blip.ID != "plane:4ac9e1" || blip.Domain != "plane" || blip.Name != "SAS4040" || blip.Category != "airliner" {
		t.Fatalf("blip: %+v", blip)
	}
	if *blip.SpeedKmh != 502.1 || *blip.Course != 190.3 || *blip.AltitudeM != 2743 || blip.Time != 998 || blip.Note != "A20N · LN-SAE" {
		t.Errorf("numbers: %v %v %v %v %q", *blip.SpeedKmh, *blip.Course, *blip.AltitudeM, blip.Time, blip.Note)
	}
	if text, _ := json.Marshal(blip); !bytes.Contains(text, []byte(`"altitude":2743`)) || bytes.Contains(text, []byte("Source")) {
		t.Errorf("as the page is told: %s", text)
	}
	cases := []struct {
		changes        map[string]any
		name, category string
	}{
		{map[string]any{"flight": "  "}, "LN-SAE", "airliner"}, {map[string]any{"flight": nil, "r": nil}, "4AC9E1", "airliner"},
		{map[string]any{"category": nil}, "SAS4040", "aircraft"}, {map[string]any{"category": "A7"}, "SAS4040", "helicopter"},
	}
	for _, c := range cases {
		if got, _ := ParseAircraft(ac(t, c.changes), 0, false); got.Name != c.name || got.Category != c.category {
			t.Errorf("%v: %s %s", c.changes, got.Name, got.Category)
		}
	}
}

func TestLeftOutOnTheGroundStaleSurfaceOrMalformed(t *testing.T) {
	for _, change := range []map[string]any{{"alt_baro": "ground"}, {"seen_pos": 61}, {"category": "C2"}, {"lat": nil},
		{"lat": 95}, {"hex": ""}, {"hex": 7}, {"lat": "59.6"}} {
		if _, ok := ParseAircraft(ac(t, change), 0, false); ok {
			t.Errorf("%v was kept", change)
		}
	}
	if _, ok := ParseAircraft("junk", 0, false); ok {
		t.Error("junk was kept")
	}
	landed, ok := ParseAircraft(ac(t, map[string]any{"alt_baro": "ground", "category": "A7"}), 1000, false)
	if !ok || *landed.AltitudeM != 0 || landed.Status != "landed" || landed.Category != "helicopter" {
		t.Errorf("a landed helicopter: %+v", landed)
	}
}

func TestMilitaryFollowsTheAdminSwitch(t *testing.T) {
	if _, ok := ParseAircraft(ac(t, map[string]any{"dbFlags": 1}), 0, false); ok {
		t.Error("a military aircraft was kept with the switch off")
	}
	if shown, ok := ParseAircraft(ac(t, map[string]any{"dbFlags": 9}), 0, true); !ok || shown.Category != "military" {
		t.Errorf("with the switch on: %+v", shown)
	}
	if other, ok := ParseAircraft(ac(t, map[string]any{"dbFlags": 8}), 0, false); !ok || other.Category != "airliner" {
		t.Errorf("another flag: %+v", other)
	}
}

func TestParseResponseUsesTheFeedClockAndToleratesJunk(t *testing.T) {
	blips := ParseResponse([]byte(`{"now": 2000000, "ac": [`+sample+`, {"hex": "x"}, null]}`), 5, false)
	if len(blips) != 1 || blips[0].Time != 1998 {
		t.Errorf("blips: %+v", blips)
	}
	if own := ParseResponse([]byte(`{"ac": [`+sample+`]}`), 500, false); len(own) != 1 || own[0].Time != 498 {
		t.Errorf("without a feed clock: %+v", own)
	}
	for _, junk := range []string{`{"ac": "no"}`, `null`, `not json`, `[1]`} {
		if got := ParseResponse([]byte(junk), 5, false); len(got) != 0 {
			t.Errorf("%s gave %v", junk, got)
		}
	}
}

func TestDefaultRulesTellShipsFromPlanes(t *testing.T) {
	plane, _ := ParseAircraft(ac(t, nil), 1000, false)
	if flags := rules.Defaults().Flags(plane, 1000, nil); len(flags) != 0 { // 502 km/h is too fast for a ship, normal for a plane
		t.Errorf("flags: %v", flags)
	}
	fast, _ := ParseAircraft(ac(t, map[string]any{"gs": 800}), 1000, false)
	if flags := rules.Defaults().Flags(fast, 1000, nil); len(flags) != 1 || flags[0] != "faster-than-sound" {
		t.Errorf("flags: %v", flags)
	}
}

type counting struct {
	mu              sync.Mutex
	answered, total int
	waits           []time.Duration
	stop            func()
}

func (c *counting) Wait(ctx context.Context, busy, idle time.Duration) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.waits = append(c.waits, idle)
	if len(c.waits) == 2 {
		c.stop()
	}
	return ctx.Err() == nil
}

func (c *counting) Asked(source string, answered bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.total++
	if answered {
		c.answered++
	}
}

func TestFollowAsksCircleAfterCircleCountsAndStops(t *testing.T) {
	var asked []string
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Path+" "+r.Header.Get("User-Agent")+" "+r.Header.Get("X-Api-Key"))
		fmt.Fprintf(w, `{"now": 1000000, "ac": [%s]}`, sample)
	}))
	defer feed.Close()
	ctx, stop := context.WithCancel(context.Background())
	keeper, p := &counting{stop: stop}, picture.New(false)
	Feed{Picture: p, Region: region.Region{PlaneCircles: []region.Circle{{Lat: 1.5, Lon: 2}, {Lat: 3, Lon: 4}}, PlaneRadiusNm: 250}, Keeper: keeper,
		IdleRound: 300 * time.Second, UserAgent: "test/1", Key: "made-up", PerDay: 100000, Clock: func() float64 { return 1000 }, Logf: t.Logf,
		BaseURL: feed.URL}.Follow(ctx)
	if len(asked) != 2 || asked[0] != "/1.5/2/250 test/1 made-up" || asked[1] != "/3/4/250 test/1 made-up" {
		t.Errorf("asked: %v", asked)
	}
	if keeper.total != 2 || keeper.answered != 2 || keeper.waits[0] != 150*time.Second {
		t.Errorf("counted %d of %d, idle pause %v", keeper.answered, keeper.total, keeper.waits)
	}
	if shown := p.Snapshot(1000); len(shown) != 1 || shown[0].Name != "SAS4040" || shown[0].Source != Source {
		t.Errorf("picture: %+v", shown)
	}
}

func TestAFailingFeedIsCountedAndSlowsTheLoopDown(t *testing.T) {
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "3600")
		http.Error(w, "slow down", http.StatusTooManyRequests)
	}))
	defer feed.Close()
	ctx, stop := context.WithCancel(context.Background())
	keeper, said := &counting{}, ""
	Feed{Picture: picture.New(false), Region: region.Nordics(), Keeper: keeper, Clock: func() float64 { return 0 },
		Logf: func(format string, args ...any) {
			said = fmt.Sprintf(format, args...)
			stop() // seen once is enough; the wait that follows ends at once
		}, BaseURL: feed.URL}.Follow(ctx)
	if keeper.total != 1 || keeper.answered != 0 || len(keeper.waits) != 0 {
		t.Errorf("counted: %d asked, %d answered, %d ordinary pauses", keeper.total, keeper.answered, len(keeper.waits))
	}
	if said != "aircraft feed: the feed answered 429; trying again in 3600 s" {
		t.Errorf("said: %q", said)
	}
}

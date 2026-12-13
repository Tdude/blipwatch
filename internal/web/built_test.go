package web

import (
	"testing"

	"github.com/Tdude/blipwatch/internal/feeds/digitraffic"
	"github.com/Tdude/blipwatch/internal/picture"
)

func addShip(p *picture.Picture, mmsi, name, when string) {
	digitraffic.Apply(p, "vessels-v2/"+mmsi+"/metadata", []byte(`{"name": "`+name+`", "type": 70}`), nil)
	digitraffic.Apply(p, "vessels-v2/"+mmsi+"/location", []byte(`{"lat": 60, "lon": 25, "sog": 5, "time": `+when+`}`), nil)
}

func TestTheMapAnswerIsBuiltOncePerTickAndTagged(t *testing.T) {
	config, now, visits := testConfig(t), 1000.2, 0
	config.Clock, config.BlipsEvery, config.Visit = func() float64 { return now }, 1, func() { visits++ }
	addShip(config.Picture, "1", "FIRST", "990")
	web := newServer(t, config)
	first := get(web, "/api/blips")
	tag := first.Header().Get("ETag")
	if first.Code != 200 || tag == "" || first.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("first: %d %q", first.Code, tag)
	}
	addShip(config.Picture, "2", "SECOND", "995")
	now = 1000.9 // the same second
	if again := get(web, "/api/blips"); again.Body.String() != first.Body.String() {
		t.Error("built again within the same tick")
	}
	if unchanged := get(web, "/api/blips", "If-None-Match", tag); unchanged.Code != 304 || unchanged.Body.Len() != 0 {
		t.Errorf("a browser that has it: %d", unchanged.Code)
	}
	now = 1001.1
	later := asked(t, web, "/api/blips")
	if len(later["blips"].([]any)) != 2 || later["time"] != 1001.1 {
		t.Errorf("the next tick: %v", later)
	}
	if visits != 4 {
		t.Errorf("%d visits counted, want 4", visits)
	}
}

func TestPeopleWithOtherRulesGetTheirOwnAnswerWithinATick(t *testing.T) {
	config := testConfig(t)
	config.BlipsEvery = 1
	addShip(config.Picture, "1", "MY GRANNY", "990")
	web := newServer(t, config)
	flagged := asked(t, web, "/api/blips")["blips"].([]any)[0].(map[string]any)["flags"].([]any)
	if len(flagged) != 1 {
		t.Fatalf("flags: %v", flagged)
	}
	if saved := put(web, "/api/rules", "application/json", `{"rules": []}`); saved.Code != 200 {
		t.Fatalf("saving: %d", saved.Code)
	}
	if flags := asked(t, web, "/api/blips")["blips"].([]any)[0].(map[string]any)["flags"].([]any); len(flags) != 0 {
		t.Errorf("the answer for the old rules was given for the new ones: %v", flags)
	}
}

func TestAShipIsOnlyAsSilentAsItsFeedHasSpoken(t *testing.T) {
	config, heard := testConfig(t), map[string]float64{}
	config.Clock = func() float64 { return 10000 }
	config.Heard = func(source string) (float64, bool) { when, known := heard[source]; return when, known }
	addShip(config.Picture, "1", "QUIET", "5000") // last report 83 minutes ago: over the hour of "gone quiet"
	web := newServer(t, config)
	flags := func() int {
		return len(asked(t, web, "/api/blips")["blips"].([]any)[0].(map[string]any)["flags"].([]any))
	}
	if flags() != 1 {
		t.Error("with nothing known about the feed, the clock decides: it should be flagged")
	}
	heard[digitraffic.Source] = 5100 // the feed itself has been silent since just after that report
	if flags() != 0 {
		t.Error("a ship was called silent though its feed has not spoken since")
	}
	heard[digitraffic.Source] = 9990 // the feed speaks, the ship does not
	if flags() != 1 {
		t.Error("the feed has spoken for an hour without this ship: it should be flagged")
	}
	heard[digitraffic.Source] = 20000 // a clock ahead of ours changes nothing
	if flags() != 1 {
		t.Error("a feed heard 'in the future' unflagged a silent ship")
	}
}

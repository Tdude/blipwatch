package picture

import (
	"encoding/json"
	"reflect"
	"testing"
)

func whole(v int) *int { return &v }

func TestThePictureComesBackAfterARestart(t *testing.T) {
	speed, port := 12.5, "HAMBURG"
	before := New(true)
	before.SetShipInfo(1, "CARGO ONE", whole(70), &port)
	before.SetShipPosition(1, Position{Lat: 60, Lon: 25, SpeedKmh: &speed, Time: 990, Status: "under way", Source: "here"})
	before.SetShipInfo(2, "GREY", whole(35), nil)
	before.SetShipPosition(2, Position{Lat: 61, Lon: 25, Time: 990})
	before.SetShipPosition(3, Position{Lat: 62, Lon: 25, Time: 990}) // has not said what it is yet
	text, err := json.Marshal(before.Save())
	if err != nil {
		t.Fatal(err)
	}
	var kept Saved
	if err := json.Unmarshal(text, &kept); err != nil {
		t.Fatal(err)
	}
	after := New(true)
	after.Restore(kept)
	if !reflect.DeepEqual(after.Snapshot(1000), before.Snapshot(1000)) || len(after.Snapshot(1000)) != 2 {
		t.Errorf("after: %+v\nbefore: %+v", after.Snapshot(1000), before.Snapshot(1000))
	}
	if after.Snapshot(1000)[0].Source != "here" {
		t.Error("the feed a position came from was lost")
	}
	after.SetShipInfo(3, "LATE", whole(80), nil)
	if len(after.Snapshot(1000)) != 3 {
		t.Error("the position of a ship that had not said what it is was lost")
	}
	hidden := New(false) // the switch was turned off while the program was down
	hidden.Restore(kept)
	if shown := hidden.Snapshot(1000); len(shown) != 1 || shown[0].Name != "CARGO ONE" {
		t.Errorf("with the switch off: %+v", shown)
	}
	newer := New(false)
	newer.SetShipInfo(1, "CARGO ONE", whole(70), nil)
	newer.SetShipPosition(1, Position{Lat: 59, Lon: 25, Time: 995})
	newer.Restore(Saved{Ships: []SavedShip{{MMSI: 1, Position: &SavedPosition{Lat: 60, Lon: 25, Time: 990}},
		{MMSI: 9, Known: true, Position: &SavedPosition{Lat: 600, Lon: 25, Time: 990}}}})
	if shown := newer.Snapshot(1000); len(shown) != 1 || shown[0].Lat != 59 {
		t.Errorf("an older kept report replaced a newer one, or a broken one got in: %+v", shown)
	}
}

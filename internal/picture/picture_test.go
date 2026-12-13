package picture

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"
)

func payload(t *testing.T, text string) map[string]any {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader([]byte(text)))
	decoder.UseNumber()
	var data map[string]any
	if err := decoder.Decode(&data); err != nil {
		t.Fatal(err)
	}
	return data
}

func at(when, lat float64) Position {
	speed, course := 10.0, 90.0
	return Position{Lat: lat, Lon: 25.0, SpeedKmh: &speed, Course: &course, Time: when}
}

func kind(n int) *int { return &n }

func TestShipPositionConvertsKnotsAndDropsNotAvailable(t *testing.T) {
	p, ok := ShipPosition(payload(t, `{"lat": 60.1, "lon": 25.2, "sog": 10.0, "cog": 104.4, "time": 5}`))
	if !ok || p.Lat != 60.1 || p.Lon != 25.2 || *p.SpeedKmh != 18.5 || *p.Course != 104.4 || p.Time != 5 {
		t.Errorf("got %+v", p)
	}
	na, _ := ShipPosition(payload(t, `{"lat": 60.1, "lon": 25.2, "sog": 102.3, "cog": 360, "time": 5}`))
	if na.SpeedKmh != nil || na.Course != nil {
		t.Errorf("not available was kept: %+v", na)
	}
	if more, _ := ShipPosition(payload(t, `{"lat": 60.1, "lon": 25.2, "sog": 102.2, "time": 5}`)); more.SpeedKmh != nil {
		t.Error("102.2 knots was kept")
	}
}

func TestShipPositionRejectsBadInput(t *testing.T) {
	for _, bad := range []string{`{"lat": 91, "lon": 181, "time": 5}`, `{"lat": "60", "lon": 25, "time": 5}`,
		`{"lat": 60, "lon": 25}`, `{"lat": true, "lon": 25, "time": 5}`, `{"lat": 60, "lon": 25, "time": null}`} {
		if _, ok := ShipPosition(payload(t, bad)); ok {
			t.Errorf("%s was accepted", bad)
		}
	}
}

func TestCategories(t *testing.T) {
	types := []*int{kind(70), kind(79), kind(80), kind(60), kind(52), kind(35), kind(37), kind(0), nil, kind(-5), kind(999)}
	want := []string{"cargo", "cargo", "tanker", "passenger", "tug", "military", "pleasure", "other", "other", "other", "other"}
	for i, shipType := range types {
		if got := ShipCategory(shipType); got != want[i] {
			t.Errorf("type %v: %q, want %q", shipType, got, want[i])
		}
	}
}

func TestBlipNeedsAKnownTypeBeforeItIsShown(t *testing.T) {
	picture := New(false)
	picture.SetShipPosition(1, at(1000, 60))
	if shown := picture.Snapshot(1000); len(shown) != 0 {
		t.Fatalf("shown before its type is known: %+v", shown)
	}
	picture.SetShipInfo(1, " NOVAM ", kind(80), nil)
	shown := picture.Snapshot(1000)
	if len(shown) != 1 || shown[0].ID != "ship:1" || shown[0].Name != "NOVAM" || shown[0].Category != "tanker" || *shown[0].SpeedKmh != 10 {
		t.Errorf("got %+v", shown)
	}
}

func TestMilitaryIsDroppedAndItsPositionsAreNotStored(t *testing.T) {
	picture := New(false)
	picture.SetShipPosition(7, at(1000, 60))
	picture.SetShipInfo(7, "GREY SHIP", kind(35), nil)
	picture.SetShipPosition(7, at(1010, 60))
	if shown := picture.Snapshot(1010); len(shown) != 0 {
		t.Errorf("a military ship is shown: %+v", shown)
	}
	if len(picture.positions) != 0 || len(picture.info) != 0 {
		t.Error("something about a military ship was stored")
	}
	if _, known := picture.CategoryOfShip(7); known {
		t.Error("a hidden ship has a category")
	}
}

func TestAdminSwitchShowsMilitary(t *testing.T) {
	picture := New(true)
	picture.SetShipInfo(7, "GREY SHIP", kind(35), nil)
	picture.SetShipPosition(7, at(1000, 60))
	if shown := picture.Snapshot(1000); len(shown) != 1 || shown[0].Category != "military" {
		t.Errorf("got %+v", shown)
	}
}

func TestOlderPositionDoesNotReplaceNewerAndStaleBlipsLeave(t *testing.T) {
	picture := New(false)
	picture.SetShipInfo(1, "A", kind(70), nil)
	picture.SetShipPosition(1, at(2000, 61))
	picture.SetShipPosition(1, at(1500, 59))
	if shown := picture.Snapshot(2000); shown[0].Lat != 61 {
		t.Errorf("an older position replaced a newer one: %+v", shown)
	}
	if shown := picture.Snapshot(2000 + maxAgeSeconds + 1); len(shown) != 0 {
		t.Errorf("a stale ship stayed: %+v", shown)
	}
}

func TestNavigationalStatus(t *testing.T) {
	want := map[string]string{"5": "moored", "1": "anchored", "0": "under way", "8": "under way", "15": "", "1.0": "", `"5"`: ""}
	for nav, status := range want {
		p, ok := ShipPosition(payload(t, `{"lat": 60.0, "lon": 25.0, "time": 5, "navStat": `+nav+`}`))
		if !ok || p.Status != status {
			t.Errorf("navStat %s: %q, want %q", nav, p.Status, status)
		}
	}
	if p, _ := ShipPosition(payload(t, `{"lat": 60.0, "lon": 25.0, "time": 5}`)); p.Status != "" {
		t.Errorf("no navStat: %q", p.Status)
	}
}

func TestNamesAndDestinationsAreTrimmedAndUnnamedShipsShowTheirNumber(t *testing.T) {
	picture := New(false)
	long, where := "  "+string(bytes.Repeat([]byte("Å"), 70)), "  HAMBURG  "
	picture.SetShipInfo(2, long, nil, &where)
	picture.SetShipInfo(1, "", kind(70), nil)
	picture.SetShipPosition(2, at(1000, 60))
	picture.SetShipPosition(1, at(1000, 60))
	shown := picture.Snapshot(1000)
	if len(shown) != 2 || shown[0].Name != "MMSI 1" || len([]rune(shown[1].Name)) != 60 || shown[1].Destination != "HAMBURG" {
		t.Errorf("got %+v", shown)
	}
	if got := []string{shown[0].ID, shown[1].ID}; !reflect.DeepEqual(got, []string{"ship:1", "ship:2"}) {
		t.Errorf("order: %v", got)
	}
}

func sizes(p *Picture) [5]int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return [5]int{len(p.positions), len(p.info), len(p.destinations), len(p.blocked), len(p.unseenSince)}
}

func TestAShipNeitherSeenNorHeardOfForADayIsForgottenAltogether(t *testing.T) {
	p := New(false)
	cargo, military, harbour := 70, MilitaryShipType, "HELSINKI"
	p.SetShipInfo(1, "GONE", &cargo, &harbour)
	p.SetShipPosition(1, Position{Lat: 60, Lon: 20, Time: 0})
	p.SetShipInfo(2, "GREY", &military, &harbour) // hidden: nothing of it is kept but its number
	p.SetShipInfo(3, "NAME ONLY", &cargo, &harbour)
	if got := sizes(p); got != [5]int{1, 2, 2, 1, 0} {
		t.Fatalf("at the start: %v", got)
	}
	p.Snapshot(maxAgeSeconds + 1) // the position ages out; the name is kept for a ship that comes back
	if got := sizes(p); got != [5]int{0, 2, 2, 1, 3} {
		t.Fatalf("after three hours: %v", got)
	}
	p.SetShipPosition(1, Position{Lat: 60, Lon: 20, Time: maxAgeSeconds + 10})
	if blips := p.Snapshot(maxAgeSeconds + 20); len(blips) != 1 || blips[0].Name != "GONE" || blips[0].Destination != "HELSINKI" {
		t.Fatalf("back after a silence, it shows at once with its name: %+v", blips)
	}
	later := float64(2*maxAgeSeconds + 100)
	p.Snapshot(later)                                  // ship 1 is gone from the map again; its wait starts here
	p.SetShipInfo(3, "NAME ONLY", &cargo, nil)         // still heard of: its wait starts again
	p.Snapshot(later + 1)                              //
	p.Snapshot(maxAgeSeconds + 1 + forgetSeconds + 10) // a day after the hidden ship was first unseen
	if got := sizes(p); got != [5]int{0, 2, 2, 0, 2} {
		t.Fatalf("the hidden ship is forgotten, the two others not yet: %v", got)
	}
	p.Snapshot(later + 1 + forgetSeconds + 10)
	if got := sizes(p); got != [5]int{0, 0, 0, 0, 0} {
		t.Fatalf("a day on, nothing is left of any of them: %v", got)
	}
	if saved := p.Save(); len(saved.Ships) != 0 {
		t.Errorf("forgotten ships are still saved: %+v", saved.Ships)
	}
}

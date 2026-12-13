package encounters

import (
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Tdude/blipwatch/internal/picture"
	"github.com/Tdude/blipwatch/internal/store"
)

func num(v float64) *float64 { return &v }

func ship(ident int, lat float64, category string, when float64) picture.Blip {
	return picture.Blip{ID: fmt.Sprintf("ship:%d", ident), Domain: "ship", Name: fmt.Sprintf("S%d", ident), Category: category,
		Lat: lat, Lon: 25.0, SpeedKmh: num(1), Course: num(0), Time: when}
}

func heli(lat, altitude, when float64) picture.Blip {
	return picture.Blip{ID: "plane:h1", Domain: "plane", Name: "HELI", Category: "helicopter", Lat: lat, Lon: 25.0,
		SpeedKmh: num(10), Course: num(0), Time: when, AltitudeM: &altitude}
}

func atSea(lat, lon float64) float64 { return 10 }

func inPort(lat, lon float64) float64 { return 0.5 }

func ids(pairs []Pair) string {
	found := []string{}
	for _, pair := range pairs {
		found = append(found, pair.A.ID+"+"+pair.B.ID)
	}
	return strings.Join(found, " ")
}

func TestClosePairsNeedAShipAnd500Metres(t *testing.T) {
	a, near, far := ship(1, 60.0, "cargo", 0), ship(2, 60.003, "cargo", 0), ship(3, 60.006, "cargo", 0) // 334 m and 667 m north
	if got := math.Round(MetersBetween(a, near)); got != 334 {
		t.Errorf("metres: %v", got)
	}
	if got := ids(ClosePairs([]picture.Blip{a, near, far})); got != "ship:1+ship:2 ship:2+ship:3" {
		t.Errorf("pairs: %s", got)
	}
	other := heli(60.001, 50, 0)
	other.ID = "plane:h2"
	if got := ClosePairs([]picture.Blip{heli(60.0, 50, 0), other}); len(got) != 0 { // two aircraft are not an encounter
		t.Errorf("two aircraft: %v", ids(got))
	}
}

func TestAnEncounterGrowsThenIsKeptWhenItEnds(t *testing.T) {
	tracker := NewTracker(atSea)
	for now := 0.0; now <= 720; now += 60 { // twelve minutes side by side
		if ended := tracker.Update([]picture.Blip{ship(1, 60.0, "cargo", now), ship(2, 60.002, "cargo", now)}, now); len(ended) != 0 {
			t.Fatalf("ended at %v", now)
		}
	}
	ongoing := tracker.Ongoing()
	if len(ongoing) != 1 || ongoing[0].Minutes() != 12 || math.Round(ongoing[0].ClosestM) != 222 || ongoing[0].CoastKm != 10 {
		t.Fatalf("ongoing: %+v", ongoing)
	}
	if together := tracker.MinutesTogether(); len(together) != 2 || together["ship:1"] != 12 || together["ship:2"] != 12 {
		t.Errorf("together: %v", together)
	}
	apart := []picture.Blip{ship(1, 60.0, "cargo", 900), ship(2, 60.5, "cargo", 900)}
	if ended := tracker.Update(apart, 720+GraceSeconds); len(ended) != 0 { // still within the grace period
		t.Error("ended within the grace period")
	}
	ended := tracker.Update(apart, 720+GraceSeconds+1)
	if len(ended) != 1 || ended[0].Minutes() != 12 || len(tracker.Ongoing()) != 0 {
		t.Errorf("ended: %+v", ended)
	}
}

func TestShortMeetingsAndMeetingsInPortAreNotKept(t *testing.T) {
	tracker := NewTracker(atSea)
	tracker.Update([]picture.Blip{ship(1, 60.0, "cargo", 0), ship(2, 60.002, "cargo", 0)}, 0)
	tracker.Update([]picture.Blip{ship(1, 60.0, "cargo", 300), ship(2, 60.002, "cargo", 300)}, 300)
	if ended := tracker.Update(nil, 300+GraceSeconds+1); len(ended) != 0 { // five minutes: too short
		t.Errorf("a short meeting was kept: %+v", ended)
	}
	harbour := NewTracker(inPort)
	for _, now := range []float64{0, 600, 1200} {
		harbour.Update([]picture.Blip{ship(1, 60.0, "cargo", now), ship(2, 60.002, "cargo", now)}, now)
	}
	if len(harbour.Ongoing()) != 0 || len(harbour.MinutesTogether()) != 0 {
		t.Error("a meeting in port was tracked")
	}
}

func TestStaleShipsHighAircraftMooredShipsAndServiceCraftDoNotCount(t *testing.T) {
	tracker := NewTracker(atSea)
	tracker.Update([]picture.Blip{ship(1, 60.0, "cargo", 0), ship(2, 60.002, "cargo", 0)}, 1000) // positions 1000 s old
	tracker.Update([]picture.Blip{ship(1, 60.0, "cargo", 1000), heli(60.0, 3000, 1000)}, 1000)
	moored := ship(2, 60.002, "cargo", 1000)
	moored.Status = "moored"
	tracker.Update([]picture.Blip{ship(1, 60.0, "cargo", 1000), moored}, 1000)
	if len(tracker.Ongoing()) != 0 {
		t.Fatalf("tracked: %+v", tracker.Ongoing())
	}
	tracker.Update([]picture.Blip{ship(1, 60.0, "cargo", 1000), heli(60.0, 40, 1000)}, 1000)
	if ongoing := tracker.Ongoing(); len(ongoing) != 1 || !strings.HasPrefix(ongoing[0].Likely(), "A helicopter visit") {
		t.Errorf("a low helicopter: %+v", ongoing)
	}
	if got := ClosePairs([]picture.Blip{ship(1, 60.0, "pilot", 0), ship(2, 60.001, "tug", 0)}); len(got) != 0 {
		t.Error("two service craft together were counted")
	}
	if got := ClosePairs([]picture.Blip{ship(1, 60.0, "pilot", 0), ship(2, 60.001, "cargo", 0)}); len(got) != 1 {
		t.Error("a pilot at a cargo ship was not counted")
	}
}

func TestLikelyReasonByKinds(t *testing.T) {
	cases := []struct{ a, b, starts string }{
		{"pilot", "cargo", "A pilot going aboard or leaving"}, {"tanker", "tanker", "Refuelling"},
		{"cargo", "tanker", "Refuelling"}, {"cargo", "passenger", ""}, {"cargo", "cargo", ""},
		{"tanker", "passenger", ""}, {"other", "cargo", "One of them is of an unlisted kind"},
	}
	for _, c := range cases {
		got := LikelyReason(ship(1, 60, c.a, 0), ship(2, 60, c.b, 0))
		if !strings.HasPrefix(got, c.starts) || (c.starts == "" && got != "") { // "": nothing dull comes to mind
			t.Errorf("%s and %s: %q", c.a, c.b, got)
		}
	}
}

func TestAHelicopterVisitAndTheNearestHelicopter(t *testing.T) {
	tracker := NewTracker(atSea)
	for now := 0.0; now <= 240; now += 40 { // four minutes: hovering, then standing on the deck
		altitude := 30.0
		if now >= 120 {
			altitude = 0
		}
		tracker.Update([]picture.Blip{ship(1, 60.0, "cargo", now), heli(60.001, altitude, now)}, now)
	}
	if visits := tracker.Ongoing(); len(visits) != 1 || visits[0].Minutes() != 4 {
		t.Fatalf("visits: %+v", visits)
	}
	near := NearestHelicopter([]picture.Blip{ship(1, 60.0, "cargo", 240), ship(2, 61.0, "cargo", 240), heli(60.001, 0, 240)}, 240)
	if near == nil || near.Ship.Name != "S1" || near.Km != 0.1 || near.Helicopters != 1 || *near.Helicopter.Altitude != 0 {
		t.Errorf("nearest: %+v", near)
	}
	if NearestHelicopter([]picture.Blip{ship(1, 60.0, "cargo", 240)}, 240) != nil {
		t.Error("a helicopter was found where there is none")
	}
}

func TestEndedEncountersAreKeptAcrossARestartAndReadFromPythonRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db", "b.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	tracker, events := NewTracker(atSea), NewEvents(db)
	for now := 0.0; now <= 660; now += 60 {
		tracker.Update([]picture.Blip{ship(1, 60.0, "cargo", now), ship(2, 60.002, "tanker", now)}, now)
	}
	for _, ended := range tracker.Update(nil, 660+GraceSeconds+1) {
		if err := events.Add(ended); err != nil {
			t.Fatal(err)
		}
	}
	// a row as the Python version writes it
	python := `{"a": {"id": "ship:7", "name": "P", "category": "pilot"}, "b": {"id": "ship:8", "name": "Q", "category": "military"}, ` +
		`"started": 5000.0, "last": 5900.0, "minutes": 15.0, "lat": 60.0, "lon": 25.0, "closest_m": 80, "coast_km": 4.2, "likely": "x"}`
	if _, err := db.Exec("INSERT INTO encounters (started, ended, a_id, b_id, detail) VALUES (5000, 5900, 'ship:7', 'ship:8', ?)", python); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if db, err = store.Open(path); err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	recent, err := NewEvents(db).Recent(RecentShown)
	if err != nil || len(recent) != 2 {
		t.Fatalf("recent: %+v %v", recent, err)
	}
	if !recent[0].Military() || recent[0].ClosestM != 80 || recent[0].CoastKm != 4.2 {
		t.Errorf("the Python row: %+v", recent[0])
	}
	want := Shown{A: Side{"ship:1", "S1", "cargo"}, B: Side{"ship:2", "S2", "tanker"}, Started: 0, Last: 660, Minutes: 11,
		Lat: 60.001, Lon: 25, ClosestM: 222, CoastKm: 10, Likely: "Refuelling or moving cargo between ships"}
	if recent[1] != want {
		t.Errorf("kept: %+v\nwant %+v", recent[1], want)
	}
	if one, _ := NewEvents(db).Recent(0); len(one) != 1 {
		t.Errorf("a limit of 0 gave %d", len(one))
	}
}

package flow

import (
	"math"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Tdude/blipwatch/internal/picture"
)

func num(v float64) *float64 { return &v }

func pos(when float64) picture.Position {
	return picture.Position{Lat: 60.0, Lon: 25.0, SpeedKmh: num(20), Course: num(90), Time: when}
}

func TestSectorVelocityAndGroups(t *testing.T) {
	want := []int{0, 0, 1, 2, 4, 6, 0}
	for at, course := range []float64{0, 22.4, 22.5, 90, 180, 270, 359} {
		if got := SectorOf(course); got != want[at] {
			t.Errorf("course %v: sector %d, want %d", course, got, want[at])
		}
	}
	if east, north := Velocity(10, 90); math.Abs(east-10) > 1e-6 || math.Abs(north) > 1e-6 {
		t.Errorf("velocity: %v %v", east, north)
	}
	for category, group := range map[string]string{"cargo": "cargo", "tanker": "tanker", "fast ferry": "passenger", "tug": "other"} {
		if got := Groups()[GroupOf(category)]; got != group {
			t.Errorf("%s is in %s, want %s", category, got, group)
		}
	}
}

func TestAPassageIsCountedOncePerCellAndDirection(t *testing.T) {
	grid := New()
	for _, when := range []float64{0, 10, 20} { // three reports inside the same cell, same heading
		grid.Add("ship:1", "cargo", pos(when))
	}
	next := pos(30)
	next.Lon = 25.05 // the next cell east
	grid.Add("ship:1", "cargo", next)
	back := pos(40)
	back.Course = num(270) // another ship the other way through the first cell
	grid.Add("ship:2", "cargo", back)
	view := grid.View("")
	i, j := CellIndex(60.0, 25.0)
	want := [][7]any{{i, j, 2, 1, 20.0, 0.0, 0}, {i, j + 1, 2, 1, 20.0, 0.0, 0}, {i, j, 6, 1, -20.0, 0.0, 0}}
	if !reflect.DeepEqual(view.Moving, want) {
		t.Errorf("moving: %v\n    want %v", view.Moving, want)
	}
	if view.Positions != 5 || *view.Since != 0 || *view.Until != 40 {
		t.Errorf("positions %d, since %v, until %v", view.Positions, *view.Since, *view.Until)
	}
}

func TestWaitingIsCountedInMinutes(t *testing.T) {
	grid := New()
	for _, when := range []float64{0, 30, 59, 60, 125, 190, 255, 320} { // a minute is counted once it has passed
		still := pos(when)
		still.SpeedKmh = num(0)
		grid.Add("ship:1", "tanker", still)
	}
	i, j := CellIndex(60.0, 25.0)
	if got := grid.View("").Dwell; !reflect.DeepEqual(got, [][3]int{{i, j, 5}}) {
		t.Errorf("dwell: %v", got)
	}
	if len(grid.View("cargo").Dwell) != 0 || grid.View("tanker").Dwell[0][2] != 5 {
		t.Error("the groups are not kept apart")
	}
}

// A report without a speed says nothing about waiting. Counted as waiting, a ship under way with a
// silent speed field left one "waiting minute" in every cell it crossed: a trail of dots (D64).
func TestAShipWithNoSpeedReportedIsNotWaiting(t *testing.T) {
	grid := New()
	for step := range 20 { // under way east through twenty cells, two reports in each, speed never given
		for _, when := range []float64{0, 70} {
			grid.Add("ship:1", "cargo", picture.Position{Lat: 60.0, Lon: 25.0 + float64(step)*CellLon,
				Time: float64(step)*100 + when, Course: num(90)})
		}
	}
	fast := pos(5000)
	fast.Course = nil // moving, direction not given: neither a passage nor waiting
	grid.Add("ship:2", "cargo", fast)
	grid.Add("ship:2", "cargo", fast)
	if view := grid.View(""); len(view.Dwell) != 0 || len(view.Moving) != 0 {
		t.Errorf("dwell %v, moving %v", view.Dwell, view.Moving)
	}
	if busy := grid.Around(60.0, 25.0); busy.WaitingMinutes != 0 {
		t.Errorf("waiting minutes: %d", busy.WaitingMinutes)
	}
}

func TestASlowReportInPassingIsNotAWaitingPlace(t *testing.T) {
	grid := New()
	slow := func(id string, lon, when float64) {
		at := pos(when)
		at.Lon, at.SpeedKmh = lon, num(1)
		grid.Add(id, "cargo", at)
	}
	slow("ship:1", 25.0, 0) // one slow report, then on its way: no minute was waited
	grid.Add("ship:1", "cargo", pos(30))
	slow("ship:1", 25.0, 200)                              // slow again: the wait starts anew, it is not 200 seconds long
	for _, when := range []float64{0, 60, 120, 180, 240} { // four minutes in another cell: counted, too few to draw
		slow("ship:2", 26.0, when)
	}
	if got := grid.View("").Dwell; len(got) != 0 {
		t.Errorf("drawn as waiting places: %v", got)
	}
	if busy := grid.Around(60.0, 26.0); busy.WaitingMinutes != 4 {
		t.Errorf("waiting minutes kept: %d", busy.WaitingMinutes)
	}
	slow("ship:2", 26.0, 300)
	if got := grid.View("").Dwell; len(got) != 1 || got[0][2] != ShownDwellMinutes {
		t.Errorf("after the fifth minute: %v", got)
	}
}

func TestTheGroupSeenMostInALane(t *testing.T) {
	grid := New()
	grid.Add("ship:1", "cargo", pos(0))
	grid.Add("ship:2", "tanker", pos(1))
	grid.Add("ship:3", "tanker", pos(2))
	row := grid.View("").Moving[0]
	if row[3] != 3 || row[6] != GroupOf("tanker") {
		t.Errorf("lane: %v", row)
	}
}

func TestSaveLoadAndNoDoubleCounting(t *testing.T) {
	grid := New()
	grid.Add("ship:1", "cargo", pos(100))
	path := filepath.Join(t.TempDir(), "deeper", "flow.json")
	if err := grid.Save(path); err != nil {
		t.Fatal(err)
	}
	again := Load(path, t.Errorf)
	if !reflect.DeepEqual(again.dump(), grid.dump()) {
		t.Errorf("loaded %+v, saved %+v", again.dump(), grid.dump())
	}
	again.Add("ship:1", "cargo", pos(100)) // the same position replayed after a restart
	if again.Positions() != 1 {
		t.Errorf("counted twice: %d", again.Positions())
	}
	east := pos(200)
	east.Lon = 25.05
	again.Add("ship:1", "cargo", east)
	if again.Positions() != 2 || len(again.View("").Moving) != 2 {
		t.Errorf("after one more: %d positions, %d lanes", again.Positions(), len(again.View("").Moving))
	}
}

func TestLoadReadsAFileWrittenByThePythonVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "flow.json")
	python := `{"version":1,"cell":[0.02,0.04],"positions":3,"since":10.0,"until":90.5,` +
		`"moving":[[0,3000,625,2,2,40.0,-0.4]],"dwell":[[1,2990,615,7]]}`
	if err := os.WriteFile(path, []byte(python), 0o644); err != nil {
		t.Fatal(err)
	}
	view := Load(path, t.Errorf).View("")
	if view.Positions != 3 || *view.Until != 90.5 || !reflect.DeepEqual(view.Moving, [][7]any{{3000, 625, 2, 2, 20.0, -0.2, 0}}) ||
		!reflect.DeepEqual(view.Dwell, [][3]int{{2990, 615, 7}}) {
		t.Errorf("view: %+v", view)
	}
}

func TestLoadToleratesMissingAndBrokenFiles(t *testing.T) {
	dir, complaints := t.TempDir(), 0
	count := func(string, ...any) { complaints++ }
	if Load(filepath.Join(dir, "none.json"), count).Positions() != 0 || complaints != 0 {
		t.Error("a missing file is not a quiet empty grid")
	}
	for name, text := range map[string]string{"version": `{"version": 99}`, "broken": `{"version"`,
		"group": `{"version":1,"cell":[0.02,0.04],"positions":3,"moving":[[9,1,1,2,2,1,1]],"dwell":[]}`} {
		path := filepath.Join(dir, name+".json")
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		if Load(path, count).Positions() != 0 {
			t.Errorf("%s: not an empty grid", name)
		}
	}
	if complaints != 3 {
		t.Errorf("%d complaints, want 3", complaints)
	}
}

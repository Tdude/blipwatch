package coast

import (
	"math"
	"testing"

	"github.com/Tdude/blipwatch"
)

func tenth(value float64) float64 { return math.Round(value*10) / 10 }

func TestDistanceToAShortShore(t *testing.T) {
	shore, err := FromLines([][][]float64{{{25.0, 60.0}, {25.1, 60.0}}}) // a short east-west shore
	if err != nil {
		t.Fatal(err)
	}
	if got := tenth(shore.Km(60.01, 25.05)); got != 1.1 {
		t.Errorf("north of the shore: %v", got)
	}
	if got := tenth(shore.Km(60.0, 25.2)); got != 5.6 { // beyond the end of the segment
		t.Errorf("past its end: %v", got)
	}
	if got := shore.Km(65.0, 5.0); got != FarKm {
		t.Errorf("far away: %v", got)
	}
	if _, err := FromLines([][][]float64{{{25.0}, {25.1, 60.0}}}); err == nil {
		t.Error("a point with one number was accepted")
	}
}

func TestThePackagedCoastline(t *testing.T) {
	packaged, err := Parse(blipwatch.Coastline)
	if err != nil {
		t.Fatal(err)
	}
	if got := packaged.Capped(60.17, 24.95); got >= 3 { // Helsinki harbour
		t.Errorf("Helsinki harbour: %v km", got)
	}
	if got := packaged.Capped(58.9, 20.5); got != FarKm { // the middle of the northern Baltic
		t.Errorf("open sea: %v km", got)
	}
	if got := packaged.Capped(60.0, 19.0); got >= 10 { // the Åland Sea
		t.Errorf("the Åland Sea: %v km", got)
	}
	if got := packaged.Capped(58.0, 20.0); got != FarKm {
		t.Errorf("the open Baltic: %v km", got)
	}
	if _, err := Parse([]byte(`{"lines": []}`)); err == nil {
		t.Error("an empty coastline was accepted")
	}
	if _, err := Parse([]byte(`nonsense`)); err == nil {
		t.Error("a broken file was accepted")
	}
}

package golden

import (
	"sort"
	"testing"
)

func TestInputIsInOrderAndOfKnownKinds(t *testing.T) {
	records, err := Input()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) == 0 {
		t.Fatal("no input lines")
	}
	if !sort.SliceIsSorted(records, func(i, j int) bool { return records[i].Received < records[j].Received }) {
		t.Error("input lines are not in the order received")
	}
	for i, record := range records {
		if record.Kind != Location && record.Kind != Metadata {
			t.Errorf("line %d: unknown kind %q", i+1, record.Kind)
		}
		if record.MMSI == nil {
			t.Errorf("line %d: no vessel number", i+1)
		}
	}
}

func TestEveryAnswerCanBeRead(t *testing.T) {
	names := []string{"about", "rules", "blips", "encounters", "destinations", "headers",
		"flow_all", "flow_cargo", "flow_tanker", "flow_passenger", "flow_other"}
	for _, name := range names {
		var answer map[string]any
		if err := Answer(name, &answer); err != nil {
			t.Error(err)
		}
	}
}

func TestBlipsAnswerHoldsTheInventedShips(t *testing.T) {
	var answer struct {
		Time  float64 `json:"time"`
		Blips []struct {
			ID    string   `json:"id"`
			Flags []string `json:"flags"`
		} `json:"blips"`
	}
	if err := Answer("blips", &answer); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, blip := range answer.Blips {
		seen[blip.ID] = true
	}
	if !seen["ship:990000001"] {
		t.Error("the first invented ship is missing")
	}
	if seen["ship:990000006"] {
		t.Error("the military ship must never be answered")
	}
}

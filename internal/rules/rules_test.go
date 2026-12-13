package rules

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Tdude/blipwatch/internal/picture"
)

func blip(change func(*picture.Blip)) picture.Blip {
	speed, course := 20.0, 90.0
	b := picture.Blip{ID: "ship:1", Domain: "ship", Name: "NOVAM", Category: "tanker", Lat: 60, Lon: 25,
		SpeedKmh: &speed, Course: &course, Time: 1000}
	if change != nil {
		change(&b)
	}
	return b
}

func speed(kmh float64) func(*picture.Blip) { return func(b *picture.Blip) { b.SpeedKmh = &kmh } }

// rule parses one rule from JSON fields, so the tests go through the same checks as the page's rules.
func rule(t *testing.T, fields string) Rule {
	t.Helper()
	set, err := Parse([]byte(`{"rules": [{"id": "r", "label": "odd", ` + fields + `}]}`))
	if err != nil {
		t.Fatalf("%s: %v", fields, err)
	}
	return set.Rules[0]
}

func TestFasterThan(t *testing.T) {
	r := rule(t, `"kind": "faster_than", "value": 60`)
	if !r.Matches(blip(speed(61)), 1000, nil) || r.Matches(blip(speed(60)), 1000, nil) {
		t.Error("61 must match and 60 must not")
	}
	if r.Matches(blip(func(b *picture.Blip) { b.SpeedKmh = nil }), 1000, nil) {
		t.Error("an unknown speed matched")
	}
}

func TestSilentForMinutes(t *testing.T) {
	r := rule(t, `"kind": "silent_for", "value": 10`)
	old := blip(func(b *picture.Blip) { b.Time = 0 })
	if !r.Matches(old, 601, nil) || r.Matches(old, 600, nil) {
		t.Error("601 s must match and 600 s must not")
	}
}

func TestInsideAndOutsideArea(t *testing.T) {
	area := `"area": {"south": 59, "west": 24, "north": 61, "east": 26}`
	north := blip(func(b *picture.Blip) { b.Lat = 62 })
	if !rule(t, `"kind": "inside", `+area).Matches(blip(nil), 0, nil) ||
		rule(t, `"kind": "outside", `+area).Matches(blip(nil), 0, nil) ||
		!rule(t, `"kind": "outside", `+area).Matches(north, 0, nil) {
		t.Error("inside and outside disagree with the box")
	}
}

func TestNameContainsIgnoresCase(t *testing.T) {
	if !rule(t, `"kind": "name_contains", "text": "nova"`).Matches(blip(nil), 0, nil) ||
		rule(t, `"kind": "name_contains", "text": "granny"`).Matches(blip(nil), 0, nil) {
		t.Error("name matching is wrong")
	}
}

func TestARuleCanApplyToADomainACategoryOrBeSwitchedOff(t *testing.T) {
	want := map[string]bool{`"applies_to": "ship"`: true, `"applies_to": "plane"`: false, `"applies_to": "cargo"`: false,
		`"applies_to": "tanker"`: true, `"enabled": false`: false}
	for fields, matches := range want {
		if got := rule(t, `"kind": "faster_than", "value": 1, `+fields).Matches(blip(nil), 0, nil); got != matches {
			t.Errorf("%s: %v, want %v", fields, got, matches)
		}
	}
}

func TestMeetsAnotherNeedsTheMinutesTogether(t *testing.T) {
	r := rule(t, `"kind": "meets_another", "value": 10`)
	if r.Matches(blip(nil), 0, nil) || r.Matches(blip(nil), 0, map[string]float64{"ship:1": 9.9}) ||
		!r.Matches(blip(nil), 0, map[string]float64{"ship:1": 10}) {
		t.Error("a meeting counts from the rule's minutes, and only when one is known")
	}
}

func TestInvalidRulesAreRejected(t *testing.T) {
	for _, fields := range []string{
		`"kind": "faster_than"`,   // no value
		`"kind": "inside"`,        // no area
		`"kind": "name_contains"`, // no text
		`"kind": "faster_than", "value": -1`,
		`"kind": "faster_than", "value": 100001`,
		`"kind": "faster_than", "value": 5, "applies_to": "spaceship"`,
		`"kind": "inside", "area": {"south": 61, "west": 24, "north": 59, "east": 26}`,
		`"kind": "inside", "area": {"south": 59, "west": 24, "north": 95, "east": 26}`,
		`"kind": "teleports", "value": 1`,
		`"kind": "faster_than", "value": 5, "surprise": true`,
		`"kind": "faster_than", "value": "fast"`,
		`"kind": "name_contains", "text": ""`,
	} {
		if _, err := Parse([]byte(`{"rules": [{"id": "r", "label": "odd", ` + fields + `}]}`)); err == nil {
			t.Errorf("%s was accepted", fields)
		}
	}
	for _, whole := range []string{
		`{"rules": [{"id": "Not A Slug", "label": "odd", "kind": "faster_than", "value": 5}]}`,
		`{"rules": [{"label": "odd", "kind": "faster_than", "value": 5}]}`,
		`{"rules": [{"id": "r", "label": "", "kind": "faster_than", "value": 5}]}`,
		`{"rules": [{"id": "r", "label": "odd", "kind": "faster_than", "value": 1}, {"id": "r", "label": "odd", "kind": "silent_for", "value": 1}]}`,
		`{}`, `{"rules": [], "more": 1}`, `{"rules": []} trailing`, `not json`, `[]`,
	} {
		if _, err := Parse([]byte(whole)); err == nil {
			t.Errorf("%s was accepted", whole)
		}
	}
	if set, err := Parse([]byte(`{"rules": []}`)); err != nil || len(set.Rules) != 0 {
		t.Errorf("no rules at all is allowed: %v", err)
	}
}

func TestGrannyNeverMatchesByDefault(t *testing.T) {
	if flags := Defaults().Flags(blip(nil), 1000, nil); len(flags) != 0 || flags == nil {
		t.Errorf("an ordinary tanker was flagged: %v", flags)
	}
	granny := blip(func(b *picture.Blip) { b.Name = "MY GRANNY" })
	if flags := Defaults().Flags(granny, 1000, nil); !reflect.DeepEqual(flags, []string{"my-granny"}) {
		t.Errorf("granny: %v", flags)
	}
}

func quiet(string, ...any) {}

func TestStoreSavesAndReloads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "rules.json")
	store := Open(path, quiet)
	if !reflect.DeepEqual(store.Get(), Defaults()) {
		t.Error("a fresh store does not hold the defaults")
	}
	mine := Set{Rules: []Rule{rule(t, `"kind": "faster_than", "value": 60`)}}
	if err := store.Replace(mine); err != nil {
		t.Fatal(err)
	}
	if again := Open(path, quiet).Get(); !reflect.DeepEqual(again, mine) {
		t.Errorf("reloaded %+v", again)
	}
	handed := store.Get()
	handed.Rules[0].ID = "changed-by-the-caller"
	if store.Get().Rules[0].ID != "r" {
		t.Error("a caller could change the store's rules from outside")
	}
}

func TestStoreFallsBackToDefaultsOnABrokenFileAndSaysSo(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rules.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	said := 0
	store := Open(path, func(string, ...any) { said++ })
	if !reflect.DeepEqual(store.Get(), Defaults()) || said != 1 {
		t.Errorf("a broken file: said %d time(s)", said)
	}
}

func TestAFileWrittenByThePythonVersionIsRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rules.json")
	python := `{"rules": [{"id": "bike", "label": "On a car", "applies_to": "all", "kind": "faster_than",
		"value": 60.0, "text": null, "area": null, "enabled": true}]}`
	if err := os.WriteFile(path, []byte(python), 0o644); err != nil {
		t.Fatal(err)
	}
	got := Open(path, quiet).Get()
	if len(got.Rules) != 1 || got.Rules[0].ID != "bike" || *got.Rules[0].Value != 60 {
		t.Errorf("got %+v", got)
	}
}

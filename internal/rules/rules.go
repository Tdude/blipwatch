// Package rules says what counts as an odd blip (docs/DECISIONS.md D10). Rules are set in the browser,
// checked on the server and kept in one JSON file. A rule says "a blip of this category that does
// this is odd, and here is what that probably means"; the same kinds cover a ship, a bike or a bag.
package rules

import (
	"strings"

	"github.com/Tdude/blipwatch/internal/picture"
)

// All is the AppliesTo of a rule for every blip.
const All = "all"

// The kinds of rule.
const (
	FasterThan   = "faster_than"
	SilentFor    = "silent_for"
	Inside       = "inside"
	Outside      = "outside"
	NameContains = "name_contains"
	MeetsAnother = "meets_another"
)

// Area is a box on the map, for "inside" and "outside" rules.
type Area struct {
	South float64 `json:"south"`
	West  float64 `json:"west"`
	North float64 `json:"north"`
	East  float64 `json:"east"`
}

// Contains says whether the point lies in the box, edges included.
func (a Area) Contains(lat, lon float64) bool {
	return a.South <= lat && lat <= a.North && a.West <= lon && lon <= a.East
}

// Rule is one rule. Value is km/h or minutes; which of Value, Text and Area is set depends on Kind.
// A Rule from Parse or Defaults is complete: the field its kind needs is there.
type Rule struct {
	ID        string   `json:"id"`
	Label     string   `json:"label"`      // what a match probably means
	AppliesTo string   `json:"applies_to"` // "all", a domain or a category
	Kind      string   `json:"kind"`
	Value     *float64 `json:"value"`
	Text      *string  `json:"text"`
	Area      *Area    `json:"area"`
	Enabled   bool     `json:"enabled"`
}

// Matches says whether the blip is odd by this rule. together is the minutes each blip has spent
// close to another at sea (nil until encounters are tracked).
func (r Rule) Matches(blip picture.Blip, now float64, together map[string]float64) bool {
	if !r.Enabled || (r.AppliesTo != All && r.AppliesTo != blip.Domain && r.AppliesTo != blip.Category) {
		return false
	}
	switch r.Kind {
	case MeetsAnother:
		minutes, meeting := together[blip.ID]
		return meeting && r.Value != nil && minutes >= *r.Value
	case FasterThan:
		return blip.SpeedKmh != nil && r.Value != nil && *blip.SpeedKmh > *r.Value
	case SilentFor:
		return r.Value != nil && now-blip.Time > *r.Value*60
	case NameContains:
		return r.Text != nil && strings.Contains(strings.ToLower(blip.Name), strings.ToLower(*r.Text))
	case Inside:
		return r.Area != nil && r.Area.Contains(blip.Lat, blip.Lon)
	case Outside:
		return r.Area != nil && !r.Area.Contains(blip.Lat, blip.Lon)
	}
	return false
}

// Set is the rules in force, in the order the page lists them.
type Set struct {
	Rules []Rule `json:"rules"`
}

// Flags returns the ids of the rules the blip matches, in order. Never nil: the page expects a list.
func (s Set) Flags(blip picture.Blip, now float64, together map[string]float64) []string {
	flags := []string{}
	for _, rule := range s.Rules {
		if rule.Matches(blip, now, together) {
			flags = append(flags, rule.ID)
		}
	}
	return flags
}

func number(v float64) *float64 { return &v }

func words(s string) *string { return &s }

// Defaults returns the rules a fresh installation starts with. A new Set each time.
func Defaults() Set {
	return Set{Rules: []Rule{
		{ID: "too-fast", Label: "Faster than any ship (a glitch, or pirates)", AppliesTo: "ship",
			Kind: FasterThan, Value: number(110), Enabled: true},
		{ID: "gone-quiet", Label: "Gone quiet (a submarine, or just out of range)", AppliesTo: "ship",
			Kind: SilentFor, Value: number(60), Enabled: true},
		{ID: "faster-than-sound", Label: "Faster than sound (a UFO, or a tailwind)", AppliesTo: "plane",
			Kind: FasterThan, Value: number(1300), Enabled: true},
		{ID: "met-at-sea", Label: "Met another at sea (smugglers, or a pilot boat)", AppliesTo: "ship",
			Kind: MeetsAnother, Value: number(10), Enabled: true},
		{ID: "helicopter-visit", Label: "Helicopter over a ship (a rescue, or a pizza delivery)",
			AppliesTo: "helicopter", Kind: MeetsAnother, Value: number(2), Enabled: true},
		{ID: "my-granny", Label: "My granny (should never be out here)", AppliesTo: All,
			Kind: NameContains, Text: words("my granny"), Enabled: true},
	}}
}

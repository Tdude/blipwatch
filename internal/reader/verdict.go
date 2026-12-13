// Package reader explains one flagged blip or one encounter in plain words, with a language model.
//
// The model is given a short list of facts the app already knows (what kind of blip, how fast, how
// far from the coast, how busy the spot usually is) and writes what most likely happened. It gets
// nothing else, and the same facts are shown next to its answer. The verdict itself is worked out
// here, in code: models did no better than always answering "routine" (docs/DECISIONS.md D17, D18).
package reader

import (
	"fmt"
	"math"

	"github.com/Tdude/blipwatch/internal/coast"
	"github.com/Tdude/blipwatch/internal/encounters"
	"github.com/Tdude/blipwatch/internal/picture"
	"github.com/Tdude/blipwatch/internal/rules"
)

// The app's own one-word assessments.
const (
	Glitch  = "glitch"
	Routine = "routine"
	Look    = "look"
	Unclear = "unclear"
)

const (
	fastestShipKmh       = 80.0 // the quickest passenger catamarans; cargo ships and tankers rarely pass 45 km/h
	nearKm               = 10.0
	heardRecentlySeconds = 600
	silentEnoughSeconds  = 1800
	coveredBy            = 3 // this many ships heard nearby means the receivers reach the spot
	meetingFarKm         = 5.0
	meetingLongMinutes   = 30.0
)

var verdictText = map[string]string{Glitch: "the report itself must be wrong", Routine: "an ordinary explanation fits",
	Look: "the usual ordinary explanations do not fit, so it deserves a second look", Unclear: "too little to say"}

// HeardNearby is how many other ships the receivers have just heard around this one.
func HeardNearby(blip picture.Blip, others []picture.Blip, now float64) int {
	kx, heard := coast.KmPerDegree*math.Cos(picture.Radians(blip.Lat)), 0
	for _, other := range others {
		if other.ID != blip.ID && other.Domain == "ship" && now-other.Time <= heardRecentlySeconds &&
			math.Hypot((other.Lon-blip.Lon)*kx, (other.Lat-blip.Lat)*coast.KmPerDegree) <= nearKm {
			heard++
		}
	}
	return heard
}

// BlipVerdict is the app's own assessment of a blip, from the same facts the model gets. "" means
// the app has no opinion: the user's own area, name and speed rules.
func BlipVerdict(blip picture.Blip, matched []rules.Rule, now float64, others []picture.Blip) string {
	if blip.Domain == "ship" && blip.SpeedKmh != nil && *blip.SpeedKmh > fastestShipKmh {
		return Glitch
	}
	silent := false
	for _, rule := range matched {
		silent = silent || rule.Kind == rules.SilentFor
	}
	switch {
	case len(matched) == 0:
		return Routine
	case !silent:
		return ""
	case blip.Status == "moored" || blip.Status == "anchored":
		return Routine
	}
	switch heard := HeardNearby(blip, others, now); {
	case heard >= coveredBy:
		return Look
	case heard == 0:
		return Routine
	}
	return Unclear
}

// EncounterVerdict is the app's own assessment of an encounter.
func EncounterVerdict(encounter encounters.Shown) string {
	switch {
	case encounter.Likely != "":
		return Routine
	case encounter.CoastKm >= meetingFarKm && encounter.Minutes >= meetingLongMinutes:
		return Look
	}
	return Unclear
}

// Assessment is the fact that tells the model the app's verdict; nothing when there is none.
func Assessment(verdict string) []string {
	if verdict == "" {
		return nil
	}
	return []string{fmt.Sprintf("The app's own assessment from these facts: %s (%s).", verdict, verdictText[verdict])}
}

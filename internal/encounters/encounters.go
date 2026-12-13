// Package encounters finds two blips that stay close to each other away from the coast.
//
// Plain geometry, checked every few seconds on the live picture. An encounter is not an accusation:
// most are pilot boats, tugs and refuelling, and each one carries a first guess at the dull
// explanation, taken from which two kinds of blip met. What moved between them, if anything, cannot
// be seen in position data (docs/DECISIONS.md D16).
package encounters

import (
	"cmp"
	"math"
	"slices"

	"github.com/Tdude/blipwatch/internal/coast"
	"github.com/Tdude/blipwatch/internal/picture"
)

const (
	CloseMeters        = 500.0 // nearer than this is close
	OpenWaterKm        = 2.0   // nearer the coast than this is a port, a quay or a narrow channel
	logMinutes         = 10.0  // shorter meetings are not kept
	shipFreshSeconds   = 400   // an anchored ship reports every three minutes
	planeFreshSeconds  = 120   // the aircraft feed comes round about every 40 s
	planeMaxAltitudeM  = 300.0 // an aircraft counts only when it is this low over a ship
	bucketDegrees      = 0.02
	secondsPerMinute   = 60
	metersPerKilometre = 1000
	// GraceSeconds: a pair is over when it has not been seen close for this long.
	GraceSeconds = 120
)

// Two of these together are at their base, waiting between jobs.
var serviceCraft = []string{"pilot", "tug", "rescue", "police", "work boat"}

// Encounter is one pair, from when it was first seen close until it was last seen so.
type Encounter struct {
	A, B     picture.Blip
	Started  float64
	Last     float64
	Lat, Lon float64 // where it began
	ClosestM float64
	CoastKm  float64
}

// Minutes is how long it has lasted.
func (e Encounter) Minutes() float64 { return (e.Last - e.Started) / secondsPerMinute }

// Likely is the dull explanation, or "" when none comes to mind.
func (e Encounter) Likely() string { return LikelyReason(e.A, e.B) }

// Side is one of the two blips, as the page is told about it.
type Side struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Category string `json:"category"`
}

// Shown is an encounter as the page shows it, and as it is kept once it has ended.
type Shown struct {
	A        Side    `json:"a"`
	B        Side    `json:"b"`
	Started  float64 `json:"started"`
	Last     float64 `json:"last"`
	Minutes  float64 `json:"minutes"`
	Lat      float64 `json:"lat"`
	Lon      float64 `json:"lon"`
	ClosestM float64 `json:"closest_m"`
	CoastKm  float64 `json:"coast_km"`
	Likely   string  `json:"likely"`
}

// Military says whether either side is a military blip.
func (s Shown) Military() bool { return s.A.Category == "military" || s.B.Category == "military" }

func side(blip picture.Blip) Side { return Side{ID: blip.ID, Name: blip.Name, Category: blip.Category} }

// Shown rounds the encounter for the page.
func (e Encounter) Shown() Shown {
	return Shown{A: side(e.A), B: side(e.B), Started: e.Started, Last: e.Last, Minutes: picture.Rounded(e.Minutes(), 1),
		Lat: picture.Rounded(e.Lat, 4), Lon: picture.Rounded(e.Lon, 4), ClosestM: math.RoundToEven(e.ClosestM),
		CoastKm: picture.Rounded(e.CoastKm, 1), Likely: e.Likely()}
}

// The first match wins.
var reasons = []struct{ category, reason string }{
	{"helicopter", "A helicopter visit: crew change, pilot transfer or a rescue exercise"},
	{"pilot", "A pilot going aboard or leaving"},
	{"tug", "A tug towing or assisting"},
	{"rescue", "A rescue boat: an exercise or someone needing help"},
	{"police", "An inspection"},
	{"work boat", "Work at sea: dredging, diving or cable laying"},
	{"fishing", "Fishing boats working together"},
}

// LikelyReason guesses the dull explanation from the two kinds of blip; "" when none comes to mind.
func LikelyReason(a, b picture.Blip) string {
	either := func(category string) bool { return a.Category == category || b.Category == category }
	for _, known := range reasons {
		if either(known.category) {
			return known.reason
		}
	}
	bothAmong := func(kinds ...string) bool {
		return slices.Contains(kinds, a.Category) && slices.Contains(kinds, b.Category)
	}
	if either("tanker") && bothAmong("tanker", "cargo") {
		return "Refuelling or moving cargo between ships"
	}
	if either("other") {
		return "One of them is of an unlisted kind: often an icebreaker or a service vessel"
	}
	return ""
}

// MetersBetween is a flat-map distance: exact enough for blips a few hundred metres apart, rough
// across hundreds of kilometres.
func MetersBetween(a, b picture.Blip) float64 {
	kx := coast.KmPerDegree * math.Cos(picture.Radians((a.Lat+b.Lat)/2))
	return math.Hypot((a.Lon-b.Lon)*kx, (a.Lat-b.Lat)*coast.KmPerDegree) * metersPerKilometre
}

func eligible(blip picture.Blip, now float64) bool {
	if blip.Domain == "plane" {
		return now-blip.Time <= planeFreshSeconds && blip.AltitudeM != nil && *blip.AltitudeM <= planeMaxAltitudeM
	}
	return blip.Status != "moored" && now-blip.Time <= shipFreshSeconds // moored means tied up at a quay
}

// Pair is two blips and the metres between them. A's id sorts before B's.
type Pair struct {
	A, B   picture.Blip
	Meters float64
}

type bucket struct{ i, j int }

// ClosePairs finds the pairs within 500 m with at least one ship, through a coarse grid instead of
// all against all, ordered by their ids. Two service craft together (pilot boats, tugs…) are left
// out: that is where they wait between jobs.
func ClosePairs(blips []picture.Blip) []Pair {
	buckets := map[bucket][]picture.Blip{}
	for _, blip := range blips {
		at := bucket{int(math.Floor(blip.Lat / bucketDegrees)), int(math.Floor(blip.Lon / bucketDegrees))}
		buckets[at] = append(buckets[at], blip)
	}
	pairs := []Pair{}
	for at, here := range buckets {
		for di := -1; di <= 1; di++ {
			for dj := -1; dj <= 1; dj++ {
				pairs = appendClose(pairs, here, buckets[bucket{at.i + di, at.j + dj}])
			}
		}
	}
	slices.SortFunc(pairs, func(x, y Pair) int { return cmp.Or(cmp.Compare(x.A.ID, y.A.ID), cmp.Compare(x.B.ID, y.B.ID)) })
	return pairs
}

func appendClose(pairs []Pair, here, around []picture.Blip) []Pair {
	for _, a := range here {
		for _, b := range around {
			if a.ID >= b.ID || (a.Domain != "ship" && b.Domain != "ship") {
				continue
			}
			if slices.Contains(serviceCraft, a.Category) && slices.Contains(serviceCraft, b.Category) {
				continue
			}
			if meters := MetersBetween(a, b); meters <= CloseMeters {
				pairs = append(pairs, Pair{a, b, meters})
			}
		}
	}
	return pairs
}

// NearHelicopter is the near miss shown when nothing has met.
type NearHelicopter struct {
	Helicopter struct {
		ID       string   `json:"id"`
		Name     string   `json:"name"`
		Altitude *float64 `json:"altitude"`
	} `json:"helicopter"`
	Ship struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"ship"`
	Km          float64 `json:"km"`
	Helicopters int     `json:"helicopters"`
}

// NearestHelicopter is the helicopter closest to any ship right now, and how far; nil without both.
func NearestHelicopter(blips []picture.Blip, now float64) *NearHelicopter {
	var ships, helicopters []picture.Blip
	for _, blip := range blips {
		if blip.Domain == "ship" && now-blip.Time <= shipFreshSeconds {
			ships = append(ships, blip)
		}
		if blip.Category == "helicopter" && now-blip.Time <= planeFreshSeconds {
			helicopters = append(helicopters, blip)
		}
	}
	var near *NearHelicopter
	nearest := math.Inf(1)
	for _, helicopter := range helicopters {
		for _, ship := range ships {
			if meters := MetersBetween(helicopter, ship); meters < nearest {
				nearest, near = meters, &NearHelicopter{Km: picture.Rounded(meters/metersPerKilometre, 1), Helicopters: len(helicopters)}
				near.Helicopter.ID, near.Helicopter.Name, near.Helicopter.Altitude = helicopter.ID, helicopter.Name, helicopter.AltitudeM
				near.Ship.ID, near.Ship.Name = ship.ID, ship.Name
			}
		}
	}
	return near
}

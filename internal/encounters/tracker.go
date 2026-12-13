package encounters

import (
	"cmp"
	"math"
	"slices"
	"sync"

	"github.com/Tdude/blipwatch/internal/picture"
)

type pairKey struct{ a, b string }

// Tracker remembers which pairs are close right now and for how long. It is safe to use from
// several goroutines.
type Tracker struct {
	coastKm func(lat, lon float64) float64
	mu      sync.Mutex
	open    map[pairKey]Encounter
	ashore  map[pairKey]float64 // pairs first seen near the coast -> last seen
}

// NewTracker takes the distance to the coast in kilometres, as coast.Coast.Capped gives it.
func NewTracker(coastKm func(lat, lon float64) float64) *Tracker {
	return &Tracker{coastKm: coastKm, open: map[pairKey]Encounter{}, ashore: map[pairKey]float64{}}
}

// Update looks at the picture as it is at now, and returns the encounters that just ended and
// lasted long enough to keep, the earliest first.
func (t *Tracker) Update(blips []picture.Blip, now float64) []Encounter {
	fresh := make([]picture.Blip, 0, len(blips))
	for _, blip := range blips {
		if eligible(blip, now) {
			fresh = append(fresh, blip)
		}
	}
	pairs := ClosePairs(fresh)
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, pair := range pairs {
		t.see(pair, now)
	}
	for key, seen := range t.ashore {
		if now-seen > GraceSeconds {
			delete(t.ashore, key)
		}
	}
	ended := []Encounter{}
	for key, encounter := range t.open {
		if now-encounter.Last > GraceSeconds {
			delete(t.open, key)
			if encounter.Minutes() >= logMinutes {
				ended = append(ended, encounter)
			}
		}
	}
	slices.SortFunc(ended, byStart)
	return ended
}

// see needs the lock held.
func (t *Tracker) see(pair Pair, now float64) {
	key := pairKey{pair.A.ID, pair.B.ID}
	if known, found := t.open[key]; found {
		known.A, known.B, known.Last, known.ClosestM = pair.A, pair.B, now, math.Min(known.ClosestM, pair.Meters)
		t.open[key] = known
		return
	}
	if _, found := t.ashore[key]; found {
		t.ashore[key] = now
		return
	}
	lat, lon := (pair.A.Lat+pair.B.Lat)/2, (pair.A.Lon+pair.B.Lon)/2
	coast := t.coastKm(lat, lon)
	if coast < OpenWaterKm {
		t.ashore[key] = now
		return
	}
	t.open[key] = Encounter{A: pair.A, B: pair.B, Started: now, Last: now, Lat: lat, Lon: lon, ClosestM: pair.Meters, CoastKm: coast}
}

func byStart(x, y Encounter) int {
	return cmp.Or(cmp.Compare(x.Started, y.Started), cmp.Compare(x.A.ID, y.A.ID), cmp.Compare(x.B.ID, y.B.ID))
}

// Ongoing is the encounters going on, the earliest first.
func (t *Tracker) Ongoing() []Encounter {
	t.mu.Lock()
	defer t.mu.Unlock()
	ongoing := make([]Encounter, 0, len(t.open))
	for _, encounter := range t.open {
		ongoing = append(ongoing, encounter)
	}
	slices.SortFunc(ongoing, byStart)
	return ongoing
}

// MinutesTogether gives, for each blip in an encounter right now, its longest one in minutes: what
// the rules check.
func (t *Tracker) MinutesTogether() map[string]float64 {
	together := map[string]float64{}
	for _, encounter := range t.Ongoing() {
		for _, id := range []string{encounter.A.ID, encounter.B.ID} {
			together[id] = math.Max(together[id], encounter.Minutes())
		}
	}
	return together
}

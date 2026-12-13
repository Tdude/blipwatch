package weather

import (
	"context"
	"math"
	"sync"

	"github.com/Tdude/blipwatch/internal/picture"
)

const (
	spotsTTL      = 1800.0 // seconds an answer for the spots is good for
	pointTTL      = 900.0  // and one for a picked place
	pointStep     = 0.05   // looked-up places are rounded to this, so nearby clicks share one answer
	maxPointsKept = 400
)

type answer struct {
	fetched float64
	hours   [][]Hour
}

// asking is one question on its way: everyone wanting the same thing waits for the same answer.
type asking struct {
	done chan struct{}
	got  answer
	err  error
}

// Weather keeps recent answers, so the page's visitors together cost the source a few requests an
// hour. Two visitors asking for the same thing at once cause one question, and when the source
// fails an old answer is given, with the time it was fetched.
type Weather struct {
	source Source
	clock  func() float64

	mu     sync.Mutex
	kept   map[Point]answer // the spots are kept under allSpots
	flying map[Point]*asking
}

var allSpots = Point{Lat: math.Inf(1)} // no place: the key the spots are kept under

// New keeps answers from source.
func New(source Source, clock func() float64) *Weather {
	return &Weather{source: source, clock: clock, kept: map[Point]answer{}, flying: map[Point]*asking{}}
}

// get returns a fresh enough kept answer, or asks: once, however many are waiting.
func (w *Weather) get(ctx context.Context, key Point, ttl float64, points []Point) (answer, error) {
	now := w.clock()
	w.mu.Lock()
	old, known := w.kept[key]
	if known && now-old.fetched <= ttl {
		w.mu.Unlock()
		return old, nil
	}
	flight, underWay := w.flying[key]
	if !underWay {
		flight = &asking{done: make(chan struct{})}
		w.flying[key] = flight
		go w.ask(key, points, now, flight)
	}
	w.mu.Unlock()
	select {
	case <-flight.done:
	case <-ctx.Done():
		return answer{}, ctx.Err()
	}
	if flight.err != nil && known {
		return old, nil // an old answer is better than none
	}
	return flight.got, flight.err
}

// ask runs apart from the visitor who caused it: if that one leaves, the others still get their answer.
func (w *Weather) ask(key Point, points []Point, now float64, flight *asking) {
	hours, err := w.source.Hours(context.Background(), points)
	flight.got, flight.err = answer{fetched: now, hours: hours}, err
	w.mu.Lock()
	delete(w.flying, key)
	if err == nil {
		if _, known := w.kept[key]; !known && len(w.kept) > maxPointsKept {
			w.forgetOldest()
		}
		w.kept[key] = flight.got
	}
	w.mu.Unlock()
	close(flight.done)
}

// forgetOldest needs the lock held. The spots are never forgotten.
func (w *Weather) forgetOldest() {
	oldest, found := Point{}, false
	for key, kept := range w.kept {
		if key != allSpots && (!found || kept.fetched < w.kept[oldest].fetched) {
			oldest, found = key, true
		}
	}
	if found {
		delete(w.kept, oldest)
	}
}

// Spots returns when the spots were fetched, and the hours of each, in the order of Spots().
func (w *Weather) Spots(ctx context.Context) (fetched float64, hours [][]Hour, err error) {
	points := make([]Point, len(spots))
	for at, spot := range spots {
		points[at] = Point{spot.Lat, spot.Lon}
	}
	got, err := w.get(ctx, allSpots, spotsTTL, points)
	return got.fetched, got.hours, err
}

func rounded(degrees float64) float64 {
	return picture.Rounded(math.RoundToEven(degrees/pointStep)*pointStep, 2)
}

// At returns the place actually looked up (rounded), its hours, and when they were fetched.
func (w *Weather) At(ctx context.Context, lat, lon float64) (at Point, hours []Hour, fetched float64, err error) {
	at = Point{rounded(lat), rounded(lon)}
	got, err := w.get(ctx, at, pointTTL, []Point{at})
	if err != nil || len(got.hours) == 0 {
		return at, nil, got.fetched, err
	}
	return at, got.hours[0], got.fetched, nil
}

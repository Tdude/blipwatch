package adsb

import (
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultPerDay is what the feed allows one address without a key; a key allows more.
	DefaultPerDay = 500

	hourSeconds   = 3600
	daySeconds    = 24 * hourSeconds
	dawn, dusk    = 5 * hourSeconds, 21 * hourSeconds // UTC: covers 07-22 in Sweden, summer and winter
	nightWeight   = 0.25                              // a night hour gets this much of what a day hour gets
	watchedFaster = 1.5                               // somebody watches: this many times the even pace
	idleSlower    = 3                                 // nobody does: this many times slower than it
	staleAfter    = 10 * time.Minute                  // a circle not answered for this long is caught up on quickly
	catchUpSlack  = 1.1                               // ... as long as the budget is at most this far behind the plan
	sameWindow    = 15 * 60                           // seconds: the feed's count ending this near midnight is the day's
)

// The day in stretches, each with its weight. The last one ends a second late, so that neither
// rounding nor a slightly fast clock asks too early.
var stretches = []struct{ end, weight float64 }{{dawn, nightWeight}, {dusk, 1}, {daySeconds + 1, nightWeight}}

// budget spreads the questions allowed in a UTC day (the feed's window too) over what is left of
// it, most of them in the daytime. What the feed says is left counts as well, so a restart does not
// start from a full budget.
type budget struct {
	perDay   int
	day      int64
	asked    int
	feedPace time.Duration // the pace of another window the feed counts in; 0 when there is none
	feedOut  bool          // nothing is left in that window
}

func toDuration(seconds float64) time.Duration { return time.Duration(seconds * float64(time.Second)) }

func timeOfDay(now float64) float64 { return math.Mod(now, daySeconds) }

// weightLeft is the rest of the day in weighted seconds.
func weightLeft(now float64) float64 {
	at, total := timeOfDay(now), 0.0
	for _, stretch := range stretches {
		if at < stretch.end {
			total += (stretch.end - at) * stretch.weight
			at = stretch.end
		}
	}
	return total
}

// waitFor is how long it takes for so many weighted seconds to pass, at most until the day is over.
func waitFor(now, weight float64) time.Duration {
	from := timeOfDay(now)
	at := from
	for _, stretch := range stretches {
		if at >= stretch.end {
			continue
		}
		if here := (stretch.end - at) * stretch.weight; weight > here {
			weight, at = weight-here, stretch.end
			continue
		}
		return toDuration(at + weight/stretch.weight - from)
	}
	return toDuration(at - from)
}

// headerNumber reads a whole number that is not negative from a header.
func headerNumber(header http.Header, name string) (int, bool) {
	number, err := strconv.Atoi(strings.TrimSpace(header.Get(name)))
	return number, err == nil && number >= 0
}

// retryAfter is how long the feed asks us to stay away, at most a day; 0 when it does not say.
func retryAfter(header http.Header) time.Duration {
	seconds, known := headerNumber(header, "Retry-After")
	if !known {
		return 0
	}
	return time.Duration(min(seconds, daySeconds)) * time.Second
}

// after is the budget once one more question has been asked. header is the feed's answer, or nil.
func (b budget) after(now float64, header http.Header) budget {
	next := budget{perDay: b.perDay, day: int64(now) / daySeconds, asked: 1}
	if next.day == b.day {
		next.asked = b.asked + 1
	}
	left, saysLeft := headerNumber(header, "X-RateLimit-Remaining")
	reset, saysReset := headerNumber(header, "X-RateLimit-Reset")
	if !saysLeft || !saysReset {
		return next
	}
	if math.Abs(float64(reset)-(daySeconds-timeOfDay(now))) <= sameWindow {
		next.asked = max(next.asked, b.perDay-left)
		return next
	}
	next.feedOut = left == 0
	next.feedPace = toDuration(float64(min(reset, daySeconds)) / float64(max(left, 1)))
	return next
}

func (b budget) spent() bool { return b.asked >= b.perDay || b.feedOut }

// untilMore is how long a spent budget stays spent.
func (b budget) untilMore(now float64) time.Duration {
	if b.asked >= b.perDay {
		return max(waitFor(now, weightLeft(now)), b.feedPace)
	}
	return b.feedPace
}

// ahead says whether no more has been asked than the plan for the day so far.
func (b budget) ahead(now float64) bool {
	return float64(b.perDay-b.asked)*catchUpSlack >= float64(b.perDay)*weightLeft(now)/weightLeft(0)
}

// pauses are the waits before the next question while somebody watches and while nobody does.
// stale says that the next circle has not been answered for a while.
func (b budget) pauses(now float64, shortest time.Duration, stale bool) (busy, idle time.Duration) {
	if b.spent() {
		wait := max(b.untilMore(now), shortest)
		return wait, wait
	}
	least := max(shortest, b.feedPace)
	share := weightLeft(now) / float64(b.perDay-b.asked)
	busy, idle = max(waitFor(now, share/watchedFaster), least), max(waitFor(now, share*idleSlower), least)
	if stale && b.ahead(now) {
		busy = least
	}
	return busy, idle
}

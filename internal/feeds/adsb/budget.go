package adsb

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultPerDay is what the feed allows one address without a key; a key allows more.
	DefaultPerDay = 500

	daySeconds    = 24 * 3600
	watchedFaster = 2                // somebody watches: this many times the even pace
	idleSlower    = 3                // nobody does: this many times slower than it
	staleAfter    = 10 * time.Minute // a circle not asked for this long is caught up on quickly
	catchUpSlack  = 1.1              // ... as long as the budget is at most this far behind the even pace
)

// budget spreads the questions allowed in a day over what is left of it. The feed counts in UTC
// days too. What its answers say is left counts as well, so a restart does not start from a full budget.
type budget struct {
	perDay   int
	day      int64
	asked    int
	feedPace time.Duration // the even pace by the feed's own count; 0 when it did not say
	feedOut  bool          // the feed says nothing is left
}

func toDuration(seconds float64) time.Duration { return time.Duration(seconds * float64(time.Second)) }

// untilNextDay ends a second late, so that neither rounding nor a slightly fast clock asks too early.
func untilNextDay(now float64) time.Duration {
	return toDuration(daySeconds + 1 - (now - float64(int64(now)/daySeconds*daySeconds)))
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
	if saysLeft && saysReset {
		next.feedOut = left == 0
		next.feedPace = toDuration(float64(min(reset, daySeconds)) / float64(max(left, 1)))
	}
	return next
}

// even is the pause that makes what is left last exactly until it is filled up again. spent is true
// when nothing is left: then it is the time until that happens.
func (b budget) even(now float64) (pause time.Duration, spent bool) {
	left := b.perDay - b.asked
	own := untilNextDay(now) / time.Duration(max(left, 1))
	return max(own, b.feedPace), left <= 0 || b.feedOut
}

// pauses are the waits before the next question while somebody watches and while nobody does.
// stale says that the next circle has not been asked for a while.
func (b budget) pauses(now float64, shortest time.Duration, stale bool) (busy, idle time.Duration) {
	even, spent := b.even(now)
	if spent {
		return max(even, shortest), max(even, shortest)
	}
	busy = even / watchedFaster
	if stale && even.Seconds() <= catchUpSlack*daySeconds/float64(b.perDay) {
		busy = shortest
	}
	return max(busy, shortest), max(min(even*idleSlower, untilNextDay(now)), shortest)
}

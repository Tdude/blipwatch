// Package keeper owns the timetable of every question to the outside (docs/GO_PLAN.md section 4).
// Visitors never cause a question: they only tell the keeper that somebody is watching, and while
// nobody is, the feeds that are asked (aircraft, Norwegian ships) are asked less often, never
// stopped. It also counts the questions, and remembers when each feed was last heard from.
package keeper

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

type tally struct{ watched, unwatched, failed int }

// Keeper is safe to use from several goroutines.
type Keeper struct {
	clock     func() time.Time
	idleAfter time.Duration

	mu        sync.Mutex
	lastVisit time.Time     // zero: nobody has looked yet
	woken     chan struct{} // closed when a visitor arrives after nobody was watching
	heard     map[string]float64
	asked     map[string]*tally
	since     time.Time // when the count began
}

// New makes a keeper that calls the map unwatched once nobody has asked for it for idleAfter.
func New(idleAfter time.Duration, clock func() time.Time) *Keeper {
	return &Keeper{clock: clock, idleAfter: idleAfter, woken: make(chan struct{}), heard: map[string]float64{},
		asked: map[string]*tally{}, since: clock()}
}

func (k *Keeper) watched() bool {
	return !k.lastVisit.IsZero() && k.clock().Sub(k.lastVisit) < k.idleAfter
}

// Watched says whether somebody has asked for the map lately.
func (k *Keeper) Watched() bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.watched()
}

// Visit is called when somebody asks for the map. The first visit after a quiet time wakes the feeds.
func (k *Keeper) Visit() {
	k.mu.Lock()
	defer k.mu.Unlock()
	wasWatched := k.watched()
	k.lastVisit = k.clock()
	if !wasWatched {
		close(k.woken)
		k.woken = make(chan struct{})
	}
}

// Wait is the pause between two questions to a feed: busy while somebody watches, idle otherwise.
// A visitor arriving during an idle pause ends it as soon as the busy pause has passed. It answers
// false when ctx ended first.
func (k *Keeper) Wait(ctx context.Context, busy, idle time.Duration) bool {
	began := time.Now()
	for {
		k.mu.Lock()
		pause, woken := idle, k.woken
		if k.watched() {
			pause = busy
		}
		k.mu.Unlock()
		left := pause - time.Since(began)
		if left <= 0 {
			return ctx.Err() == nil
		}
		timer := time.NewTimer(left)
		select {
		case <-ctx.Done():
			timer.Stop()
			return false
		case <-woken:
			timer.Stop()
		case <-timer.C:
		}
	}
}

func seconds(when time.Time) float64 { return float64(when.UnixMilli()) / 1000 }

// Asked counts one question to a feed. A question that was answered also counts as hearing from it.
func (k *Keeper) Asked(source string, answered bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	count, known := k.asked[source]
	if !known {
		count = &tally{}
		k.asked[source] = count
	}
	if k.watched() {
		count.watched++
	} else {
		count.unwatched++
	}
	if !answered {
		count.failed++
		return
	}
	k.heard[source] = seconds(k.clock())
}

// Heard notes that a feed that sends by itself just sent something.
func (k *Keeper) Heard(source string) {
	k.HeardAt(source, seconds(k.clock()))
}

// HeardAt notes when a feed was last heard from, when that is known from elsewhere (a restart).
func (k *Keeper) HeardAt(source string, when float64) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.heard[source] = when
}

// LastHeard is when the feed was last heard from, in seconds since 1970; false when never.
func (k *Keeper) LastHeard(source string) (float64, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	when, known := k.heard[source]
	return when, known
}

// Report says in one line how many questions each feed was asked since the last report, and starts
// the count again. "" when nothing was asked.
func (k *Keeper) Report() string {
	k.mu.Lock()
	defer k.mu.Unlock()
	names := make([]string, 0, len(k.asked))
	for name := range k.asked {
		names = append(names, name)
	}
	slices.Sort(names)
	parts := make([]string, 0, len(names))
	for _, name := range names {
		count := k.asked[name]
		part := fmt.Sprintf("%s %d watched + %d unwatched", name, count.watched, count.unwatched)
		if count.failed > 0 {
			part += fmt.Sprintf(" (%d failed)", count.failed)
		}
		parts = append(parts, part)
	}
	minutes := k.clock().Sub(k.since).Minutes()
	k.asked, k.since = map[string]*tally{}, k.clock()
	if len(parts) == 0 {
		return ""
	}
	return fmt.Sprintf("questions asked in the last %.0f min: %s", minutes, strings.Join(parts, "; "))
}

package identity

import "sync"

const maxThrottleKeys = 10_000

type throttled struct {
	events []float64
	used   uint64 // a counter, so the order of last use is known
}

// Throttle allows at most limit events per key within window seconds. Kept in memory: a restart forgets.
type Throttle struct {
	limit  int
	window float64
	mu     sync.Mutex
	keys   map[string]throttled
	clock  uint64
}

// NewThrottle returns an empty throttle.
func NewThrottle(limit int, window float64) *Throttle {
	return &Throttle{limit: limit, window: window, keys: map[string]throttled{}}
}

// Full says whether key has used up its events, forgetting those older than the window.
func (t *Throttle) Full(key string, now float64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	known, found := t.keys[key]
	if !found {
		return false
	}
	recent := make([]float64, 0, len(known.events))
	for _, when := range known.events {
		if now-when < t.window {
			recent = append(recent, when)
		}
	}
	t.keys[key] = throttled{events: recent, used: known.used}
	return len(recent) >= t.limit
}

// Add counts one event for key. When someone is cycling through keys, the one used longest ago is
// forgotten, and the rest are kept.
func (t *Throttle) Add(key string, now float64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	known, found := t.keys[key]
	if !found && len(t.keys) >= maxThrottleKeys {
		oldest, first := "", true
		for other, entry := range t.keys {
			if first || entry.used < t.keys[oldest].used {
				oldest, first = other, false
			}
		}
		delete(t.keys, oldest)
	}
	t.clock++
	events := append(append([]float64{}, known.events...), now)
	t.keys[key] = throttled{events: events, used: t.clock}
}

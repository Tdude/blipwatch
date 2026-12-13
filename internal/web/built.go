package web

import (
	"encoding/json"
	"math"
	"sync"

	"github.com/Tdude/blipwatch/internal/rules"
)

const builtAtMost = 64 // different sets of rules remembered within one tick

// builtBlips is the map answer, built once per tick for each set of rules and sent as it is to
// everyone it fits: a thousand visitors cost one build a second, not a thousand.
type builtBlips struct {
	every float64 // seconds a tick lasts; 0 builds the answer for every request
	mu    sync.Mutex
	tick  float64
	found map[string]asset
}

// get returns the answer for these rules at now, building it when nobody has asked this tick.
// Building happens under the lock: the others asking for the same thing wait for it instead of
// building it too.
func (b *builtBlips) get(now float64, current rules.Set, seesMilitary bool, build func(now float64) (asset, error)) (asset, error) {
	if b.every <= 0 {
		return build(now)
	}
	key, err := json.Marshal(struct {
		Rules    []rules.Rule
		Military bool
	}{current.Rules, seesMilitary})
	if err != nil {
		return asset{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if tick := math.Floor(now / b.every); b.found == nil || tick != b.tick || len(b.found) >= builtAtMost {
		b.tick, b.found = tick, map[string]asset{}
	}
	if made, known := b.found[string(key)]; known {
		return made, nil
	}
	made, err := build(now)
	if err != nil {
		return asset{}, err
	}
	b.found[string(key)] = made
	return made, nil
}

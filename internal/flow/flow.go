// Package flow is the flow grid: where blips travel and where they wait, added up over time.
//
// The map is cut into small cells. For each cell the grid keeps, per group of vessels:
//   - passages per compass sector (8 of them), with the summed velocity, so two-way lanes do not cancel out;
//   - minutes spent nearly still (ports, anchorages).
//
// It keeps growing from the live stream while the app runs. Only these sums are stored, no tracks
// (docs/DECISIONS.md D13).
package flow

import (
	"math"
	"slices"
	"sync"

	"github.com/Tdude/blipwatch/internal/picture"
)

const (
	CellLat      = 0.02 // about 2.2 km
	CellLon      = 0.04 // about 2.2 km at 60 degrees north
	sectors      = 8
	movingKmh    = 2.0 // slower than this counts as waiting
	dwellSeconds = 60  // one waiting minute per vessel and cell, counted once it has waited that long there
	// ShownDwellMinutes: a cell with fewer waiting minutes in all is not drawn as a waiting place.
	ShownDwellMinutes = 5
	version           = 1
	waiting           = -1 // in place of a sector: the vessel was nearly still
)

var groups = []string{"cargo", "tanker", "passenger", "other"}

// Groups are the groups of vessels the grid keeps apart. A new list each time.
func Groups() []string { return slices.Clone(groups) }

// GroupOf is the number of the group a category belongs to.
func GroupOf(category string) int {
	if category == "fast ferry" {
		category = "passenger"
	}
	if at := slices.Index(groups, category); at >= 0 {
		return at
	}
	return slices.Index(groups, "other")
}

// CellIndex is the cell a point lies in.
func CellIndex(lat, lon float64) (i, j int) {
	return int(math.Floor(lat / CellLat)), int(math.Floor(lon / CellLon))
}

// SectorOf: 0 = north, 2 = east, 4 = south, 6 = west; each sector is 45 degrees wide, centred on its direction.
func SectorOf(course float64) int {
	turned := math.Mod(course, 360)
	if turned < 0 {
		turned += 360
	}
	return int(math.Floor((turned+22.5)/45)) % sectors
}

// Velocity is the (east, north) parts of a speed. Course is degrees clockwise from north.
func Velocity(speedKmh, course float64) (east, north float64) {
	angle := picture.Radians(course)
	return speedKmh * math.Sin(angle), speedKmh * math.Cos(angle)
}

type movingKey struct{ group, i, j, sector int }

type movingSum struct {
	n      int
	vx, vy float64
}

type dwellKey struct{ group, i, j int }

type lastSeen struct {
	i, j, sector int
	time         float64
}

// Grid holds the sums. It is safe to use from several goroutines. Add is called for every accepted
// position, in time order per vessel.
type Grid struct {
	mu          sync.Mutex
	moving      map[movingKey]*movingSum
	movingOrder []movingKey // in the order first seen, which is the order the answers list them in
	dwell       map[dwellKey]int
	dwellOrder  []dwellKey
	last        map[string]lastSeen
	positions   int
	since       *float64
	until       *float64
	loadedUntil *float64 // positions up to here were counted before a restart
}

// New is an empty grid.
func New() *Grid {
	return &Grid{moving: map[movingKey]*movingSum{}, dwell: map[dwellKey]int{}, last: map[string]lastSeen{}}
}

// Add counts one position of a blip of that category.
func (g *Grid) Add(blipID, category string, position picture.Position) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.loadedUntil != nil && position.Time <= *g.loadedUntil {
		return // already counted in the file this grid was loaded from
	}
	g.positions++
	if when := position.Time; g.since == nil || when < *g.since {
		g.since = &when
	}
	if when := position.Time; g.until == nil || when > *g.until {
		g.until = &when
	}
	group := GroupOf(category)
	i, j := CellIndex(position.Lat, position.Lon)
	last, seen := g.last[blipID]
	if position.SpeedKmh == nil {
		return // speed not reported: neither moving nor waiting can be said (D64)
	}
	if *position.SpeedKmh >= movingKmh {
		if position.Course == nil {
			return // moving, but which way is not reported
		}
		sector := SectorOf(*position.Course)
		if seen && last.i == i && last.j == j && last.sector == sector {
			return // still the same passage
		}
		vx, vy := Velocity(*position.SpeedKmh, *position.Course)
		g.addPassage(movingKey{group, i, j, sector}, movingSum{1, vx, vy})
		g.last[blipID] = lastSeen{i, j, sector, position.Time}
		return
	}
	if !seen || last.i != i || last.j != j || last.sector != waiting {
		g.last[blipID] = lastSeen{i, j, waiting, position.Time} // starts waiting here; nothing counted yet
		return
	}
	if position.Time-last.time >= dwellSeconds { // still slow in the same cell a minute later
		g.addDwell(dwellKey{group, i, j}, 1)
		g.last[blipID] = lastSeen{i, j, waiting, position.Time}
	}
}

// addPassage and addDwell need the lock held.
func (g *Grid) addPassage(key movingKey, more movingSum) {
	sum, known := g.moving[key]
	if !known {
		sum = &movingSum{}
		g.moving[key] = sum
		g.movingOrder = append(g.movingOrder, key)
	}
	sum.n += more.n
	sum.vx += more.vx
	sum.vy += more.vy
}

func (g *Grid) addDwell(key dwellKey, minutes int) {
	if _, known := g.dwell[key]; !known {
		g.dwellOrder = append(g.dwellOrder, key)
	}
	g.dwell[key] += minutes
}

// Positions is how many positions have been counted.
func (g *Grid) Positions() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.positions
}

// View is what the page draws. Moving rows are [i, j, sector, passages, mean east km/h, mean north
// km/h, the group seen most there]; dwell rows are [i, j, minutes].
type View struct {
	Positions int        `json:"positions"`
	Since     *float64   `json:"since"`
	Until     *float64   `json:"until"`
	Cell      [2]float64 `json:"cell"`
	Groups    []string   `json:"groups"`
	Moving    [][7]any   `json:"moving"`
	Dwell     [][3]int   `json:"dwell"`
}

type cellSector struct{ i, j, sector int }

type cell struct{ i, j int }

// View adds the sums up for one group ("cargo"…), or for all of them when group is "".
func (g *Grid) View(group string) View {
	wanted := -1
	if group != "" {
		wanted = slices.Index(groups, group)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	type lane struct {
		movingSum
		most, mostGroup int
	}
	lanes, laneOrder := map[cellSector]*lane{}, []cellSector{}
	for _, key := range g.movingOrder {
		if wanted >= 0 && key.group != wanted {
			continue
		}
		at, sum := cellSector{key.i, key.j, key.sector}, g.moving[key]
		found, known := lanes[at]
		if !known {
			found = &lane{mostGroup: key.group}
			lanes[at] = found
			laneOrder = append(laneOrder, at)
		}
		found.n += sum.n
		found.vx += sum.vx
		found.vy += sum.vy
		if sum.n > found.most {
			found.most, found.mostGroup = sum.n, key.group
		}
	}
	minutes, cellOrder := map[cell]int{}, []cell{}
	for _, key := range g.dwellOrder {
		if wanted >= 0 && key.group != wanted {
			continue
		}
		at := cell{key.i, key.j}
		if _, known := minutes[at]; !known {
			cellOrder = append(cellOrder, at)
		}
		minutes[at] += g.dwell[key]
	}
	view := View{Positions: g.positions, Since: g.since, Until: g.until, Cell: [2]float64{CellLat, CellLon},
		Groups: Groups(), Moving: make([][7]any, 0, len(laneOrder)), Dwell: make([][3]int, 0, len(cellOrder))}
	for _, at := range laneOrder {
		found := lanes[at]
		n := float64(found.n)
		view.Moving = append(view.Moving, [7]any{at.i, at.j, at.sector, found.n,
			picture.Rounded(found.vx/n, 1), picture.Rounded(found.vy/n, 1), found.mostGroup})
	}
	for _, at := range cellOrder {
		if minutes[at] >= ShownDwellMinutes {
			view.Dwell = append(view.Dwell, [3]int{at.i, at.j, minutes[at]})
		}
	}
	return view
}

// Busy is how busy a spot has been: passages and waiting minutes in its cell and the eight around
// it, all groups added together, and how many hours the grid covers.
type Busy struct {
	Passages       int
	WaitingMinutes int
	Hours          float64
}

// Around adds up what the grid knows about a spot.
func (g *Grid) Around(lat, lon float64) Busy {
	ci, cj := CellIndex(lat, lon)
	near := func(i, j int) bool { return i >= ci-1 && i <= ci+1 && j >= cj-1 && j <= cj+1 }
	g.mu.Lock()
	defer g.mu.Unlock()
	busy := Busy{}
	for key, sum := range g.moving {
		if near(key.i, key.j) {
			busy.Passages += sum.n
		}
	}
	for key, minutes := range g.dwell {
		if near(key.i, key.j) {
			busy.WaitingMinutes += minutes
		}
	}
	if g.since != nil && g.until != nil {
		busy.Hours = (*g.until - *g.since) / 3600
	}
	return busy
}

// Hours is how long a time the grid covers.
func (g *Grid) Hours() float64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.since == nil || g.until == nil {
		return 0
	}
	return (*g.until - *g.since) / 3600
}

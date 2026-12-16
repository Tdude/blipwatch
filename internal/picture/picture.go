package picture

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"sync"
)

const (
	maxAgeSeconds      = 3 * 3600  // a ship silent for longer than this leaves the picture
	planeMaxAgeSeconds = 24 * 3600 // aircraft stay until their feed stops showing them; when it is silent, this long
	forgetSeconds      = 24 * 3600 // a ship neither seen nor heard of for this long is forgotten altogether
	nameLength         = 60
	destinationLength  = 40
)

type shipInfo struct {
	name     string
	shipType *int
}

// Picture is the latest known position of every blip, kept in memory. Feeds write, web requests
// read snapshots; it is safe to use from several goroutines.
//
// Military vessels (AIS type 35) are dropped here unless the admin switch is on (D7, D11): their
// positions are not stored, shown or scored. A vessel is shown only once its type is known.
type Picture struct {
	mu           sync.Mutex
	showMilitary bool
	positions    map[int64]Position
	info         map[int64]shipInfo
	blocked      map[int64]struct{}
	destinations map[int64]string
	unseenSince  map[int64]float64 // ships known by name or hidden, with no position: since when
	planes       map[string]Blip
}

// New returns an empty picture.
func New(showMilitary bool) *Picture {
	return &Picture{showMilitary: showMilitary, positions: map[int64]Position{}, info: map[int64]shipInfo{},
		blocked: map[int64]struct{}{}, destinations: map[int64]string{}, unseenSince: map[int64]float64{},
		planes: map[string]Blip{}}
}

// Cut trims the text and keeps at most limit characters.
func Cut(text string, limit int) string {
	trimmed := []rune(strings.TrimSpace(text))
	if len(trimmed) > limit {
		trimmed = trimmed[:limit]
	}
	return string(trimmed)
}

// SetShipInfo records what a ship says it is. shipType is nil when the feed did not send a whole
// number; destination is nil when it did not send text.
func (p *Picture) SetShipInfo(mmsi int64, name string, shipType *int, destination *string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.unseenSince, mmsi) // heard of just now: the wait before it is forgotten starts again
	if shipType != nil && *shipType == MilitaryShipType && !p.showMilitary {
		p.blocked[mmsi] = struct{}{}
		delete(p.positions, mmsi)
		delete(p.info, mmsi)
		delete(p.destinations, mmsi)
		return
	}
	if destination != nil {
		p.destinations[mmsi] = Cut(*destination, destinationLength)
	}
	delete(p.blocked, mmsi)
	p.info[mmsi] = shipInfo{name: Cut(name, nameLength), shipType: shipType}
}

// SetShipPosition records a report, unless the ship is hidden or a newer report is already known.
func (p *Picture) SetShipPosition(mmsi int64, position Position) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, hidden := p.blocked[mmsi]; hidden {
		return
	}
	if known, found := p.positions[mmsi]; !found || position.Time >= known.Time {
		p.positions[mmsi] = position
	}
}

// CategoryOfShip is the category of a vessel that may be shown; false while its type is unknown or it is hidden.
func (p *Picture) CategoryOfShip(mmsi int64) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	info, found := p.info[mmsi]
	if !found {
		return "", false
	}
	return ShipCategory(info.shipType), true
}

// ShowMilitary says whether the admin switch is on.
func (p *Picture) ShowMilitary() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.showMilitary
}

// SetShowMilitary is the admin switch, while running. Off forgets every military blip at once; on
// lets them in as they report.
func (p *Picture) SetShowMilitary(on bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.showMilitary = on
	if on {
		clear(p.blocked)
		return
	}
	for mmsi, info := range p.info {
		if info.shipType != nil && *info.shipType == MilitaryShipType {
			delete(p.info, mmsi)
			delete(p.positions, mmsi)
			delete(p.destinations, mmsi)
			p.blocked[mmsi] = struct{}{}
		}
	}
	for id, plane := range p.planes {
		if plane.Category == "military" {
			delete(p.planes, id)
		}
	}
}

// SetPlanes records aircraft. They arrive complete, so each one simply replaces what was known
// about it, unless a newer report is already known.
func (p *Picture) SetPlanes(planes []Blip) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, plane := range planes {
		if known, found := p.planes[plane.ID]; !found || plane.Time >= known.Time {
			p.planes[plane.ID] = plane
		}
	}
}

// ForgetPlanesBefore drops aircraft last seen before when: the feed has been asked everywhere since
// then and no longer shows them. While it does not answer nothing is dropped, so the last known
// aircraft stay on the map (D68).
func (p *Picture) ForgetPlanesBefore(when float64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for id, plane := range p.planes {
		if plane.Time < when {
			delete(p.planes, id)
		}
	}
}

// Snapshot returns ships with a known type whose position is fresh and the last known aircraft,
// ships first, each group ordered by id. Older ones are forgotten.
func (p *Picture) Snapshot(now float64) []Blip {
	p.mu.Lock()
	defer p.mu.Unlock()
	for id, plane := range p.planes {
		if now-plane.Time > planeMaxAgeSeconds {
			delete(p.planes, id)
		}
	}
	for mmsi, position := range p.positions {
		if now-position.Time > maxAgeSeconds {
			delete(p.positions, mmsi)
		}
	}
	p.forgetUnheard(now)
	ships := make([]int64, 0, len(p.positions))
	for mmsi := range p.positions {
		if _, known := p.info[mmsi]; known {
			ships = append(ships, mmsi)
		}
	}
	slices.Sort(ships)
	blips := make([]Blip, 0, len(ships)+len(p.planes))
	for _, mmsi := range ships {
		blips = append(blips, p.shipBlip(mmsi))
	}
	planes := make([]Blip, 0, len(p.planes))
	for _, plane := range p.planes {
		planes = append(planes, plane)
	}
	slices.SortFunc(planes, func(a, b Blip) int { return cmp.Compare(a.ID, b.ID) })
	return append(blips, planes...)
}

// forgetUnheard drops what is known of a ship that has had no position, and has not been heard of,
// for forgetSeconds. Without it every ship ever heard stays in memory for as long as the program
// runs (D63). A name is kept that long after the position is gone because names arrive seldom: a
// ship back from a few hours of silence should show at once. The lock must be held.
func (p *Picture) forgetUnheard(now float64) {
	waits := func(mmsi int64) bool { // true when the ship is to be forgotten now
		if _, seen := p.positions[mmsi]; seen {
			delete(p.unseenSince, mmsi)
			return false
		}
		since, waiting := p.unseenSince[mmsi]
		if !waiting {
			p.unseenSince[mmsi] = now
			return false
		}
		return now-since > forgetSeconds
	}
	for mmsi := range p.info {
		if waits(mmsi) {
			delete(p.info, mmsi)
			delete(p.destinations, mmsi)
			delete(p.unseenSince, mmsi)
		}
	}
	for mmsi := range p.blocked {
		if waits(mmsi) {
			delete(p.blocked, mmsi)
			delete(p.unseenSince, mmsi)
		}
	}
}

// shipBlip builds the blip of a ship whose position and info are known. The lock must be held.
func (p *Picture) shipBlip(mmsi int64) Blip {
	position, info := p.positions[mmsi], p.info[mmsi]
	name := info.name
	if name == "" {
		name = fmt.Sprintf("MMSI %d", mmsi)
	}
	return Blip{ID: fmt.Sprintf("ship:%d", mmsi), Domain: "ship", Name: name, Category: ShipCategory(info.shipType),
		Lat: position.Lat, Lon: position.Lon, SpeedKmh: position.SpeedKmh, Course: position.Course,
		Time: position.Time, Status: position.Status, Destination: p.destinations[mmsi], Source: position.Source}
}

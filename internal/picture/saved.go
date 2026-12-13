package picture

import "slices"

// SavedShip is one ship as it is kept across a restart.
type SavedShip struct {
	MMSI        int64          `json:"mmsi"`
	Known       bool           `json:"known"` // it has said what it is (name and type)
	Name        string         `json:"name,omitempty"`
	Type        *int           `json:"type,omitempty"`
	Destination string         `json:"destination,omitempty"`
	Position    *SavedPosition `json:"position,omitempty"`
}

// SavedPosition is a ship's last report.
type SavedPosition struct {
	Lat    float64  `json:"lat"`
	Lon    float64  `json:"lon"`
	Speed  *float64 `json:"speed,omitempty"`
	Course *float64 `json:"course,omitempty"`
	Time   float64  `json:"time"`
	Status string   `json:"status,omitempty"`
	Source string   `json:"source,omitempty"`
}

// Saved is the picture as it is kept across a restart: the ships. Aircraft are not kept: they are
// all asked for again within a minute, and a kept one would be too old to show.
type Saved struct {
	Ships []SavedShip `json:"ships"`
}

// Save copies out every ship, ordered by number. Hidden (military) ships are not in the picture,
// so they are not in the copy either.
func (p *Picture) Save() Saved {
	p.mu.Lock()
	defer p.mu.Unlock()
	numbers := map[int64]struct{}{}
	for mmsi := range p.info {
		numbers[mmsi] = struct{}{}
	}
	for mmsi := range p.positions {
		numbers[mmsi] = struct{}{}
	}
	saved := Saved{Ships: make([]SavedShip, 0, len(numbers))}
	for mmsi := range numbers {
		ship := SavedShip{MMSI: mmsi, Destination: p.destinations[mmsi]}
		if info, known := p.info[mmsi]; known {
			ship.Known, ship.Name, ship.Type = true, info.name, info.shipType
		}
		if at, known := p.positions[mmsi]; known {
			ship.Position = &SavedPosition{Lat: at.Lat, Lon: at.Lon, Speed: at.SpeedKmh, Course: at.Course,
				Time: at.Time, Status: at.Status, Source: at.Source}
		}
		saved.Ships = append(saved.Ships, ship)
	}
	slices.SortFunc(saved.Ships, func(a, b SavedShip) int { return int(a.MMSI - b.MMSI) })
	return saved
}

// Restore puts kept ships back, through the same doors the feeds use: a ship that is military is
// refused again unless the switch is on, and a newer report already known is not replaced.
func (p *Picture) Restore(saved Saved) {
	for _, ship := range saved.Ships {
		if ship.Known {
			destination := ship.Destination
			p.SetShipInfo(ship.MMSI, ship.Name, ship.Type, &destination)
		}
		if at := ship.Position; at != nil && at.Lat >= -90 && at.Lat <= 90 && at.Lon >= -180 && at.Lon <= 180 {
			p.SetShipPosition(ship.MMSI, Position{Lat: at.Lat, Lon: at.Lon, SpeedKmh: at.Speed, Course: at.Course,
				Time: at.Time, Status: at.Status, Source: at.Source})
		}
	}
}

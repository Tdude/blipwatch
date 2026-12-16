package picture

import (
	"slices"
	"strings"
)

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

// SavedPlane is one aircraft as it is kept across a restart. The page is not told a blip's source,
// so it is named here.
type SavedPlane struct {
	Blip
	From string `json:"from"`
}

// Saved is the picture as it is kept across a restart. Aircraft are kept because their feed allows
// few questions a day: after a restart it may not answer for hours (D68).
type Saved struct {
	Ships  []SavedShip  `json:"ships"`
	Planes []SavedPlane `json:"planes,omitempty"`
}

// Save copies out every ship, ordered by number, and every aircraft, ordered by id. Hidden (military) ships are not in the picture,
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
	for _, plane := range p.planes {
		saved.Planes = append(saved.Planes, SavedPlane{Blip: plane, From: plane.Source})
	}
	slices.SortFunc(saved.Planes, func(a, b SavedPlane) int { return strings.Compare(a.ID, b.ID) })
	return saved
}

func onEarth(lat, lon float64) bool { return lat >= -90 && lat <= 90 && lon >= -180 && lon <= 180 }

// RestorePlanes puts kept aircraft back; military ones only while the switch is on.
func (p *Picture) RestorePlanes(saved Saved) {
	military := p.ShowMilitary()
	planes := make([]Blip, 0, len(saved.Planes))
	for _, kept := range saved.Planes {
		plane := kept.Blip
		plane.Source = kept.From
		if plane.ID == "" || plane.Domain != "plane" || !onEarth(plane.Lat, plane.Lon) || (plane.Category == "military" && !military) {
			continue
		}
		planes = append(planes, plane)
	}
	p.SetPlanes(planes)
}

// Restore puts kept ships back, through the same doors the feeds use: a ship that is military is
// refused again unless the switch is on, and a newer report already known is not replaced.
func (p *Picture) Restore(saved Saved) {
	for _, ship := range saved.Ships {
		if ship.Known {
			destination := ship.Destination
			p.SetShipInfo(ship.MMSI, ship.Name, ship.Type, &destination)
		}
		if at := ship.Position; at != nil && onEarth(at.Lat, at.Lon) {
			p.SetShipPosition(ship.MMSI, Position{Lat: at.Lat, Lon: at.Lon, SpeedKmh: at.Speed, Course: at.Course,
				Time: at.Time, Status: at.Status, Source: at.Source})
		}
	}
}

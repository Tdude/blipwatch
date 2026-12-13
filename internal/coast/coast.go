// Package coast tells how far a point is from the nearest coast, from the packaged coastline. It is
// used to tell open water from a port.
//
// The coastline is 1:10 million: small islands are missing and shores are simplified, so treat the
// answer as "roughly this far", good to a kilometre or two.
package coast

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"

	"github.com/Tdude/blipwatch/internal/picture"
)

const (
	bucketDegrees = 0.25
	// FarKm is answered when no coast lies within the neighbouring buckets (it is at least this far).
	FarKm = 15.0
	// KmPerDegree of latitude.
	KmPerDegree = 111.2
)

type segment struct{ lon1, lat1, lon2, lat2 float64 }

type bucket struct{ i, j int }

// Coast is a coastline, filed so the segments near a point are found without reading them all.
type Coast struct {
	buckets map[bucket][]segment
}

func bucketOf(lat, lon float64) bucket {
	return bucket{int(math.Floor(lat / bucketDegrees)), int(math.Floor(lon / bucketDegrees))}
}

// FromLines files every segment of the lines (each a list of [lon, lat] points) under each bucket
// its bounding box touches.
func FromLines(lines [][][]float64) (*Coast, error) {
	buckets := map[bucket][]segment{}
	for _, line := range lines {
		for at := 0; at+1 < len(line); at++ {
			from, to := line[at], line[at+1]
			if len(from) < 2 || len(to) < 2 {
				return nil, errors.New("coast: a point without both a longitude and a latitude")
			}
			s := segment{from[0], from[1], to[0], to[1]}
			low := bucketOf(math.Min(s.lat1, s.lat2), math.Min(s.lon1, s.lon2))
			high := bucketOf(math.Max(s.lat1, s.lat2), math.Max(s.lon1, s.lon2))
			for i := low.i; i <= high.i; i++ {
				for j := low.j; j <= high.j; j++ {
					buckets[bucket{i, j}] = append(buckets[bucket{i, j}], s)
				}
			}
		}
	}
	return &Coast{buckets: buckets}, nil
}

// Parse reads the packaged coastline file: {"lines": [[[lon, lat], ...], ...]}.
func Parse(file []byte) (*Coast, error) {
	var data struct {
		Lines [][][]float64 `json:"lines"`
	}
	if err := json.Unmarshal(file, &data); err != nil {
		return nil, fmt.Errorf("coast: %w", err)
	}
	if len(data.Lines) == 0 {
		return nil, errors.New("coast: the coastline file holds no lines")
	}
	return FromLines(data.Lines)
}

// distance to a short segment, on a flat map scaled for this latitude (fine at these sizes).
func (s segment) distance(lat, lon float64) float64 {
	kx := KmPerDegree * math.Cos(picture.Radians(lat))
	ax, ay := (s.lon1-lon)*kx, (s.lat1-lat)*KmPerDegree
	bx, by := (s.lon2-lon)*kx, (s.lat2-lat)*KmPerDegree
	dx, dy := bx-ax, by-ay
	t := 0.0
	if length := dx*dx + dy*dy; length != 0 {
		t = math.Max(0, math.Min(1, -(ax*dx+ay*dy)/length))
	}
	return math.Hypot(ax+t*dx, ay+t*dy)
}

// Km is the distance to the nearest coast in the point's bucket and the eight around it, or FarKm
// when there is none there. It can be more than FarKm: see Capped.
func (c *Coast) Km(lat, lon float64) float64 {
	at, nearest, found := bucketOf(lat, lon), 0.0, false
	for di := -1; di <= 1; di++ {
		for dj := -1; dj <= 1; dj++ {
			for _, s := range c.buckets[bucket{at.i + di, at.j + dj}] {
				if d := s.distance(lat, lon); !found || d < nearest {
					nearest, found = d, true
				}
			}
		}
	}
	if !found {
		return FarKm
	}
	return nearest
}

// Capped is Km, but never more than FarKm: what the encounters use.
func (c *Coast) Capped(lat, lon float64) float64 {
	return math.Min(c.Km(lat, lon), FarKm)
}

// Package region is the part of the world the app watches. One is built in today.
package region

// Circle is the centre of one circle asked from the aircraft feed.
type Circle struct{ Lat, Lon float64 }

// Region is where the map starts and where aircraft are asked for.
type Region struct {
	Name          string
	HomeLon       float64
	HomeLat       float64
	HomeSpan      float64 // degrees of longitude across the screen at the start
	PlaneCircles  []Circle
	PlaneRadiusNm int // nautical miles; the feed's maximum is 250
}

// Nordics is the built-in region.
func Nordics() Region {
	return Region{Name: "Nordics", HomeLon: 18.0, HomeLat: 62.5, HomeSpan: 34.0, PlaneRadiusNm: 250,
		PlaneCircles: []Circle{{Lat: 56.5, Lon: 11.5}, {Lat: 59.5, Lon: 18.5}, {Lat: 60.5, Lon: 8.0}, {Lat: 61.5, Lon: 26.5},
			{Lat: 65.0, Lon: 14.0}, {Lat: 66.5, Lon: 25.0}, {Lat: 69.5, Lon: 20.0}}}
}

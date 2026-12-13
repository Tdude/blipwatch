// Package weather is the paddling weather: wind, waves, water temperature and sea level for a
// place, judged against a paddler's own limits.
//
// Source: Open-Meteo (open-meteo.com), no key, free for non-commercial use, CC BY 4.0. Two requests
// per lookup, one for the sea and one for the air, each for many places at once. Forecasts come
// from models that are coarse near the coast: a guide for planning, not for navigation
// (docs/DECISIONS.md D29).
//
// The verdict is worked out here, not by a language model (D18): each value against its limit.
package weather

import (
	"fmt"
	"slices"
)

const (
	// Attribution must be shown wherever the weather is shown.
	Attribution = "Weather: Open-Meteo.com, CC BY 4.0"

	laterHours = 6   // "later today" in the outlook
	nearLimit  = 0.8 // from this share of a limit the verdict is "careful"
	coldMargin = 3.0 // water this many degrees above the minimum is still "careful"
)

// The verdicts.
const (
	Go      = "go"
	Careful = "careful"
	No      = "no"
	Unknown = "unknown"
)

// The region served: the app is not a weather lookup for the whole world.
const minLat, maxLat, minLon, maxLon = 50.0, 75.0, -5.0, 40.0

// InRegion says whether weather is looked up for the place.
func InRegion(lat, lon float64) bool {
	return lat >= minLat && lat <= maxLat && lon >= minLon && lon <= maxLon
}

// Hour is the conditions for one hour at one place. Nil where the source has no value (waves close to land).
type Hour struct {
	Time       float64  `json:"time"`
	Wind       *float64 `json:"wind"`        // m/s
	Gust       *float64 `json:"gust"`        // m/s
	WindFrom   *float64 `json:"wind_from"`   // degrees
	Wave       *float64 `json:"wave"`        // significant wave height, m
	WavePeriod *float64 `json:"wave_period"` // s
	WaveFrom   *float64 `json:"wave_from"`   // degrees
	Water      *float64 `json:"water"`       // sea surface temperature, °C
	SeaLevel   *float64 `json:"sea_level"`   // m above mean sea level, tide included
	Air        *float64 `json:"air"`         // °C
}

// Limits is what one paddler will go out in.
type Limits struct {
	Wind  float64 // m/s, most
	Gust  float64 // m/s, most
	Wave  float64 // m, most
	Water float64 // °C, least
}

// DefaultLimits are used where a visitor has set none.
func DefaultLimits() Limits { return Limits{Wind: 8, Gust: 12, Wave: 1, Water: 3} }

type finding struct{ level, reason string }

// over judges a value that must stay under its limit; nothing when it is well under, or unknown.
func over(value *float64, limit float64, what, unit string) []finding {
	switch {
	case value == nil:
		return nil
	case *value > limit:
		return []finding{{No, fmt.Sprintf("%s %.6g %s, over your limit of %.6g", what, *value, unit, limit)}}
	case *value >= limit*nearLimit:
		return []finding{{Careful, fmt.Sprintf("%s %.6g %s, close to your limit of %.6g", what, *value, unit, limit)}}
	}
	return nil
}

func cold(water *float64, limit float64) []finding {
	switch {
	case water == nil:
		return nil
	case *water < limit:
		return []finding{{No, fmt.Sprintf("water %.6g °C, colder than your limit of %.6g", *water, limit)}}
	case *water < limit+coldMargin:
		return []finding{{Careful, fmt.Sprintf("water %.6g °C, close to your limit of %.6g", *water, limit)}}
	}
	return nil
}

// Verdict is "go", "careful" or "no" for one hour against the limits, with the reasons for that
// level; "unknown" without wind. The list of reasons is never nil.
func Verdict(hour Hour, limits Limits) (level string, reasons []string) {
	if hour.Wind == nil {
		return Unknown, []string{"no wind forecast for this place"}
	}
	found := slices.Concat(over(hour.Wind, limits.Wind, "wind", "m/s"), over(hour.Gust, limits.Gust, "gusts", "m/s"),
		over(hour.Wave, limits.Wave, "waves", "m"), cold(hour.Water, limits.Water))
	level = Go
	if len(found) > 0 {
		level = Careful
	}
	if slices.ContainsFunc(found, func(f finding) bool { return f.level == No }) {
		level = No
	}
	reasons = []string{}
	for _, f := range found {
		if f.level == level {
			reasons = append(reasons, f.reason)
		}
	}
	if hour.Wave == nil {
		reasons = append(reasons, "no wave forecast here (too close to land for the model)")
	}
	return level, reasons
}

// Later is the worst hour of the next few.
type Later struct {
	Level   string   `json:"level"`
	Reasons []string `json:"reasons"`
	Time    float64  `json:"time"`
}

// Outlook is now, and the worst hour of the next few: a place that is fine now can be a bad idea by
// the time you land.
type Outlook struct {
	Level   string   `json:"level"`
	Reasons []string `json:"reasons"`
	Now     *Hour    `json:"now"`
	Later   *Later   `json:"later"`
}

var rank = map[string]int{Go: 0, Unknown: 1, Careful: 2, No: 3}

// Judge works out the outlook for a place from its hours, the first being now.
func Judge(hours []Hour, limits Limits) Outlook {
	if len(hours) == 0 {
		return Outlook{Level: Unknown, Reasons: []string{"no forecast for this place"}}
	}
	level, reasons := Verdict(hours[0], limits)
	outlook := Outlook{Level: level, Reasons: reasons, Now: &hours[0]}
	for _, hour := range hours[1:min(len(hours), laterHours+1)] {
		level, reasons := Verdict(hour, limits)
		if outlook.Later == nil || rank[level] > rank[outlook.Later.Level] { // the first of the worst
			outlook.Later = &Later{Level: level, Reasons: reasons, Time: hour.Time}
		}
	}
	return outlook
}

// Spot is a place paddlers go, on water open enough for the wave model to have an answer.
type Spot struct {
	Name     string
	Lat, Lon float64
}

// Spots is the list the page shows. A new list each time.
func Spots() []Spot { return slices.Clone(spots) }

var spots = []Spot{
	{"Stockholm archipelago, Sandhamn", 59.28, 18.95}, {"Landsort", 58.72, 17.90}, {"Nynäshamn", 58.88, 17.98},
	{"Norrtälje, Kapellskär", 59.72, 19.10}, {"Öregrund", 60.36, 18.50}, {"Gävle bay", 60.75, 17.40},
	{"Höga kusten", 62.95, 18.60}, {"Umeå, Holmön", 63.75, 20.80}, {"Luleå archipelago", 65.45, 22.40},
	{"Västervik", 57.75, 16.85}, {"Oskarshamn", 57.27, 16.60}, {"Öland, north", 57.40, 17.20},
	{"Gotland, Visby", 57.65, 18.15}, {"Gotland, Fårö", 58.00, 19.35}, {"Karlskrona", 56.05, 15.60},
	{"Ystad", 55.38, 13.85}, {"Öresund, Helsingborg", 56.05, 12.65}, {"Gothenburg archipelago", 57.65, 11.70},
	{"Bohuslän, Smögen", 58.35, 11.15}, {"Koster", 58.88, 10.95},
	{"Åland, Mariehamn", 60.05, 19.95}, {"Åland, Kökar", 59.90, 20.90}, {"Turku archipelago, Nagu", 60.10, 21.90},
	{"Hanko", 59.78, 22.95}, {"Helsinki, Suomenlinna", 60.10, 24.98}, {"Porvoo archipelago", 60.20, 25.75},
	{"Kotka", 60.38, 26.95}, {"Rauma", 61.13, 21.30}, {"Vaasa, Kvarken", 63.20, 21.20}, {"Oulu", 65.05, 25.20},
	{"Tallinn bay", 59.50, 24.75}, {"Oslofjord, Drøbak", 59.65, 10.60}, {"Kristiansand", 58.05, 8.05},
	{"Stavanger", 59.00, 5.50}, {"Bergen, Sotra", 60.30, 4.95}, {"Ålesund", 62.45, 6.00},
	{"Trondheimsfjord", 63.50, 10.40}, {"Bodø, Saltstraumen", 67.25, 14.35}, {"Lofoten, Henningsvær", 68.10, 14.20},
	{"Tromsø", 69.70, 18.90}, {"Copenhagen", 55.70, 12.70}, {"Bornholm", 55.10, 14.65},
}

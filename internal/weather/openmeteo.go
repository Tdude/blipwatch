package weather

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Tdude/blipwatch/internal/picture"
)

const (
	marineURL   = "https://marine-api.open-meteo.com/v1/marine"
	airURL      = "https://api.open-meteo.com/v1/forecast"
	userAgent   = "ship-map/0.1"
	hoursAhead  = 12 // how far ahead a lookup reaches
	timeout     = 20 * time.Second
	largestBody = 16 << 20
)

var (
	seaFields = []string{"wave_height", "wave_period", "wave_direction", "sea_surface_temperature", "sea_level_height_msl"}
	airFields = []string{"wind_speed_10m", "wind_gusts_10m", "wind_direction_10m", "temperature_2m"}
)

// Point is a place to look up.
type Point struct{ Lat, Lon float64 }

// Source gives the next hours at each of the points, in their order.
type Source interface {
	Hours(ctx context.Context, points []Point) ([][]Hour, error)
}

// column reads value i of a named list in an "hourly" block; nil when it is not a number.
func column(block map[string]any, field string, i int) *float64 {
	values, isList := block[field].([]any)
	if !isList || i < 0 || i >= len(values) {
		return nil
	}
	if value, isNumber := picture.Number(values[i]); isNumber {
		return &value
	}
	return nil
}

func hourly(answer any) map[string]any {
	place, _ := answer.(map[string]any)
	block, _ := place["hourly"].(map[string]any)
	return block
}

// ParsePlace reads one place's hours from the two answers (decoded with json.Number). The air
// answer sets the times; the sea one may be missing.
func ParsePlace(sea, air any) []Hour {
	airHours, seaHours := hourly(air), hourly(sea)
	times, isList := airHours["time"].([]any)
	if !isList {
		return nil
	}
	seaAt := map[float64]int{}
	if seaTimes, isList := seaHours["time"].([]any); isList {
		for at, stamp := range seaTimes {
			if when, isNumber := picture.Number(stamp); isNumber {
				seaAt[when] = at
			}
		}
	}
	hours := make([]Hour, 0, len(times))
	for at, stamp := range times {
		when, isNumber := picture.Number(stamp)
		if !isNumber {
			continue
		}
		hour := Hour{Time: when, Wind: column(airHours, "wind_speed_10m", at), Gust: column(airHours, "wind_gusts_10m", at),
			WindFrom: column(airHours, "wind_direction_10m", at), Air: column(airHours, "temperature_2m", at)}
		if seaIndex, found := seaAt[when]; found {
			hour.Wave, hour.WavePeriod = column(seaHours, "wave_height", seaIndex), column(seaHours, "wave_period", seaIndex)
			hour.WaveFrom, hour.Water = column(seaHours, "wave_direction", seaIndex), column(seaHours, "sea_surface_temperature", seaIndex)
			hour.SeaLevel = column(seaHours, "sea_level_height_msl", seaIndex)
		}
		hours = append(hours, hour)
	}
	return hours
}

// OpenMeteo asks Open-Meteo for the next hours at a list of places, in two requests.
type OpenMeteo struct {
	HTTP      *http.Client // nil: one with a 20 s timeout
	AirURL    string       // "": the real one
	MarineURL string       // "": the real one
	// Asked is told about every request and whether it was answered. May be nil.
	Asked func(answered bool)
}

func joined(points []Point, pick func(Point) float64) string {
	parts := make([]string, len(points))
	for at, point := range points {
		parts[at] = strconv.FormatFloat(pick(point), 'f', 3, 64)
	}
	return strings.Join(parts, ",")
}

func (o *OpenMeteo) ask(ctx context.Context, address string, points []Point, fields []string, extra url.Values) (places []any, err error) {
	if o.Asked != nil {
		defer func() { o.Asked(err == nil) }()
	}
	query := url.Values{"latitude": {joined(points, func(p Point) float64 { return p.Lat })},
		"longitude": {joined(points, func(p Point) float64 { return p.Lon })}, "hourly": {strings.Join(fields, ",")},
		"forecast_hours": {strconv.Itoa(hoursAhead)}, "timeformat": {"unixtime"}, "timezone": {"UTC"}}
	for name, values := range extra {
		query[name] = values
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address+"?"+query.Encode(), nil)
	if err != nil {
		return nil, errors.New("weather source could not be asked")
	}
	request.Header.Set("User-Agent", userAgent)
	client := o.HTTP
	if client == nil {
		client = &http.Client{Timeout: timeout}
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, errors.New("weather source unreachable")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("weather source answered %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, largestBody))
	if err != nil {
		return nil, errors.New("weather source unreachable")
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var data any
	if err := decoder.Decode(&data); err != nil {
		return nil, errors.New("weather source sent something unreadable")
	}
	places, isList := data.([]any)
	if !isList {
		places = []any{data} // one place comes back bare, several as a list
	}
	if len(places) != len(points) {
		return nil, errors.New("weather source answered for a different number of places")
	}
	return places, nil
}

func orDefault(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

// Hours asks for the air and then the sea. Wind alone is still worth showing, so a failed sea
// answer is not an error.
func (o *OpenMeteo) Hours(ctx context.Context, points []Point) ([][]Hour, error) {
	if len(points) == 0 {
		return nil, nil
	}
	air, err := o.ask(ctx, orDefault(o.AirURL, airURL), points, airFields, url.Values{"wind_speed_unit": {"ms"}})
	if err != nil {
		return nil, err
	}
	sea, err := o.ask(ctx, orDefault(o.MarineURL, marineURL), points, seaFields, nil)
	if err != nil {
		sea = make([]any, len(points))
	}
	hours := make([][]Hour, len(points))
	for at := range points {
		hours[at] = ParsePlace(sea[at], air[at])
	}
	return hours, nil
}

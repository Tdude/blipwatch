package web

import (
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"

	"github.com/Tdude/blipwatch/internal/weather"
)

const (
	lookupsPerMinute = 20 // per visitor: each new place costs the weather source two requests
	lookupWindow     = 60.0
)

// seesWeather: the paddling weather is for everyone, or (BLIPWATCH_WEATHER=private) only for people
// who are signed in.
func (s *server) seesWeather(found viewer) bool {
	return s.config.Weather != nil && (!s.config.WeatherMembersOnly || found.user != nil)
}

// weatherFor answers 503 or 401 when this visitor gets no weather.
func (s *server) weatherFor(w http.ResponseWriter, r *http.Request) bool {
	found, ok := s.who(w, r)
	if !ok {
		return false
	}
	if s.config.Weather == nil {
		fail(w, http.StatusServiceUnavailable, "Paddling weather is switched off on this installation.")
		return false
	}
	if !s.seesWeather(found) {
		fail(w, http.StatusUnauthorized, "Sign in to see the paddling weather.")
		return false
	}
	return true
}

// within reads a number from the query, or the fallback when it is not there.
func within(query url.Values, name string, fallback *float64, low, high float64) (float64, error) {
	if !query.Has(name) {
		if fallback == nil {
			return 0, fmt.Errorf("%s is needed", name)
		}
		return *fallback, nil
	}
	value, err := strconv.ParseFloat(query.Get(name), 64)
	if err != nil || math.IsNaN(value) || value < low || value > high {
		return 0, fmt.Errorf("%s must be a number from %v to %v", name, low, high)
	}
	return value, nil
}

// limitsOf reads a paddler's limits from the query; what is not given is the default.
func limitsOf(query url.Values) (weather.Limits, error) {
	limits := weather.DefaultLimits()
	var err error
	for _, field := range []struct {
		name      string
		into      *float64
		low, high float64
	}{{"wind", &limits.Wind, 0, 40}, {"gust", &limits.Gust, 0, 40}, {"wave", &limits.Wave, 0, 10}, {"water", &limits.Water, -2, 30}} {
		if *field.into, err = within(query, field.name, field.into, field.low, field.high); err != nil {
			return weather.Limits{}, err
		}
	}
	return limits, nil
}

type judgedPlace struct {
	Name string  `json:"name"`
	Lat  float64 `json:"lat"`
	Lon  float64 `json:"lon"`
	weather.Outlook
}

type spotsAnswer struct {
	Fetched     float64       `json:"fetched"`
	Attribution string        `json:"attribution"`
	Spots       []judgedPlace `json:"spots"`
}

func (s *server) paddling(w http.ResponseWriter, r *http.Request) {
	limits, err := limitsOf(r.URL.Query())
	if err != nil {
		fail(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if !s.weatherFor(w, r) {
		return
	}
	fetched, hours, err := s.config.Weather.Spots(r.Context())
	if err != nil {
		fail(w, http.StatusServiceUnavailable, fmt.Sprintf("No weather right now: %v.", err))
		return
	}
	reply := spotsAnswer{Fetched: fetched, Attribution: weather.Attribution, Spots: make([]judgedPlace, 0, len(hours))}
	for at, spot := range weather.Spots() {
		if at < len(hours) {
			reply.Spots = append(reply.Spots, judgedPlace{spot.Name, spot.Lat, spot.Lon, weather.Judge(hours[at], limits)})
		}
	}
	answer(w, r, reply)
}

type pointAnswer struct {
	judgedPlace
	Fetched     float64 `json:"fetched"`
	Attribution string  `json:"attribution"`
}

func (s *server) paddlingPoint(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	lat, err := within(query, "lat", nil, -90, 90)
	if err != nil {
		fail(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	lon, err := within(query, "lon", nil, -180, 180)
	if err != nil {
		fail(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	limits, err := limitsOf(query)
	if err != nil {
		fail(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if !weather.InRegion(lat, lon) {
		fail(w, http.StatusUnprocessableEntity, "That place is outside the area this map covers.")
		return
	}
	if !s.weatherFor(w, r) {
		return
	}
	host, _ := s.sender(r)
	who, now := clientOf(host), s.config.Clock()
	if s.lookups.Full(who, now) {
		fail(w, http.StatusTooManyRequests, "Too many places at once. Try again in a minute.")
		return
	}
	s.lookups.Add(who, now)
	at, hours, fetched, err := s.config.Weather.At(r.Context(), lat, lon)
	if err != nil {
		fail(w, http.StatusServiceUnavailable, fmt.Sprintf("No weather right now: %v.", err))
		return
	}
	answer(w, r, pointAnswer{judgedPlace{"", at.Lat, at.Lon, weather.Judge(hours, limits)}, fetched, weather.Attribution})
}

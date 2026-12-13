package web

import (
	"context"
	"strings"
	"testing"

	"github.com/Tdude/blipwatch/internal/weather"
)

type steady struct{ wind, gust, wave, water float64 }

func (s steady) Hours(ctx context.Context, points []weather.Point) ([][]weather.Hour, error) {
	hours := make([][]weather.Hour, len(points))
	for at := range hours {
		hours[at] = []weather.Hour{{Wind: &s.wind, Gust: &s.gust, Wave: &s.wave, Water: &s.water}}
	}
	return hours, nil
}

func TestPaddlingAddresses(t *testing.T) {
	config := testConfig(t)
	config.Weather = weather.New(steady{7, 9, 0.4, 10}, config.Clock)
	web := newServer(t, config)
	body := asked(t, web, "/api/paddling")
	spots := body["spots"].([]any)
	first := spots[0].(map[string]any)
	if len(spots) != len(weather.Spots()) || first["level"] != "careful" || first["name"] != weather.Spots()[0].Name || body["fetched"] != 1000.0 {
		t.Errorf("spots: %d, first %v", len(spots), first)
	}
	if first["later"] != nil || first["now"].(map[string]any)["sea_level"] != nil || len(first["reasons"].([]any)) != 1 {
		t.Errorf("the first spot: %v", first)
	}
	about := asked(t, web, "/api/about")
	if !strings.Contains(body["attribution"].(string), "Open-Meteo") || !strings.Contains(about["attribution"].(string), "Open-Meteo") ||
		about["paddling"] != true {
		t.Errorf("credit: %v / %v", body["attribution"], about)
	}
	if strict := asked(t, web, "/api/paddling?wind=5")["spots"].([]any)[0].(map[string]any); strict["level"] != "no" {
		t.Errorf("the paddler's own limit must decide: %v", strict) // wind 7 over a limit of 5
	}
	here := asked(t, web, "/api/paddling/point?lat=59.01&lon=18.02&wind=20")
	if here["lat"] != 59.0 || here["lon"] != 18.0 || here["level"] != "go" || here["now"].(map[string]any)["wind"] != 7.0 || here["name"] != "" {
		t.Errorf("a picked place: %v", here)
	}
	for _, refused := range []string{"/api/paddling/point?lat=10&lon=18", "/api/paddling?wind=900", "/api/paddling?wave=deep",
		"/api/paddling/point?lon=18", "/api/paddling/point?lat=59&lon=NaN", "/api/paddling?water=-3"} {
		if got := get(web, refused); got.Code != 422 || !strings.Contains(got.Body.String(), "detail") {
			t.Errorf("%s: %d %s", refused, got.Code, got.Body.String())
		}
	}
	last := 0
	for range 25 {
		last = get(web, "/api/paddling/point?lat=59&lon=18").Code
	}
	if last != 429 {
		t.Errorf("the 25th place in a minute: %d", last)
	}
	off := newServer(t, testConfig(t))
	if get(off, "/api/paddling").Code != 503 || get(off, "/api/paddling/point?lat=59&lon=18").Code != 503 ||
		asked(t, off, "/api/about")["paddling"] != false {
		t.Error("switched off, the weather still answers")
	}
}

type down struct{}

func (down) Hours(ctx context.Context, points []weather.Point) ([][]weather.Hour, error) {
	return nil, context.DeadlineExceeded
}

func TestNoWeatherIsSaidPlainly(t *testing.T) {
	config := testConfig(t)
	config.Weather = weather.New(down{}, config.Clock)
	if got := get(newServer(t, config), "/api/paddling"); got.Code != 503 || !strings.Contains(got.Body.String(), "No weather right now") {
		t.Errorf("%d %s", got.Code, got.Body.String())
	}
}

func TestPrivateWeatherIsForSignedInPeopleOnly(t *testing.T) {
	config := testConfig(t)
	config.Weather, config.WeatherMembersOnly = weather.New(steady{3, 5, 0.3, 12}, config.Clock), true
	if err := config.Accounts.Add("friend", "paddle-paddle-1", false); err != nil {
		t.Fatal(err)
	}
	web := newServer(t, config)
	visitor, friend := visit(t, web), visit(t, web)
	about := visitor.get("/api/about")
	if about["paddling"] != false || strings.Contains(about["attribution"].(string), "Open-Meteo") {
		t.Errorf("a visitor's about: %v", about)
	}
	if visitor.send("GET", "/api/paddling", "", "").Code != 401 || visitor.send("GET", "/api/paddling/point?lat=59&lon=18", "", "").Code != 401 {
		t.Error("a visitor got the private weather")
	}
	if friend.send("POST", "/api/login", "json", `{"name": "friend", "password": "paddle-paddle-1"}`).Code != 200 {
		t.Fatal("the friend could not sign in")
	}
	if friend.get("/api/about")["paddling"] != true || friend.send("GET", "/api/paddling", "", "").Code != 200 ||
		friend.get("/api/paddling/point?lat=59&lon=18")["level"] != "go" {
		t.Error("the friend did not get the weather")
	}
}

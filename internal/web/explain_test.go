package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Tdude/blipwatch/internal/encounters"
	"github.com/Tdude/blipwatch/internal/feeds/digitraffic"
	"github.com/Tdude/blipwatch/internal/picture"
	"github.com/Tdude/blipwatch/internal/reader"
)

type cannedChat struct{ calls int }

func (c *cannedChat) Name() string { return "fake-model" }

func (c *cannedChat) Complete(ctx context.Context, messages []reader.Message) (string, error) {
	c.calls++
	return "<think>hmm</think> A ship went fast. Probably a glitch. Nothing here stands out.", nil
}

// explained posts to /api/explain as JSON.
func explained(t *testing.T, web http.Handler, body string) (int, map[string]any) {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/api/explain", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	web.ServeHTTP(response, request)
	var got map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil {
		t.Fatalf("%d %s", response.Code, response.Body.String())
	}
	return response.Code, got
}

func twoShips(t *testing.T) Config {
	t.Helper()
	config := testConfig(t)
	config.Tracker = encounters.NewTracker(func(lat, lon float64) float64 { return 10 })
	config.CoastKm = func(lat, lon float64) float64 { return 10 }
	for mmsi, ship := range map[string][2]string{"1": {"FAST", "58.9"}, "2": {"NEAR", "58.902"}} {
		digitraffic.Apply(config.Picture, "vessels-v2/"+mmsi+"/metadata", []byte(`{"name": "`+ship[0]+`", "type": 70}`), nil)
		digitraffic.Apply(config.Picture, "vessels-v2/"+mmsi+"/location",
			[]byte(`{"lat": `+ship[1]+`, "lon": 20.5, "sog": 80.0, "cog": 10, "navStat": 0, "time": 990}`), nil)
	}
	for now := 0.0; now <= 990; now += 30 {
		config.Tracker.Update(config.Picture.Snapshot(990), now)
	}
	return config
}

func factsOf(answer map[string]any) string {
	lines := []string{}
	for _, fact := range answer["facts"].([]any) {
		lines = append(lines, fact.(string))
	}
	return strings.Join(lines, "\n")
}

func TestExplainABlipAndAnEncounter(t *testing.T) {
	config, chat := twoShips(t), &cannedChat{}
	config.Reader = reader.New(chat)
	web := newServer(t, config)
	code, answer := explained(t, web, `{"blip": "ship:1"}`)
	facts := factsOf(answer)
	if code != 200 || answer["model"] != "fake-model" || answer["text"] != "A ship went fast. Probably a glitch. Nothing here stands out." ||
		answer["verdict"] != "glitch" {
		t.Fatalf("%d %v", code, answer)
	}
	for _, part := range []string{"faster than 110 km/h", "FAST: a cargo (ship)", "about 10.0 km from the coast", "Time now: 1970-01-01 00:16 UTC."} {
		if !strings.Contains(facts, part) {
			t.Errorf("%q is not among the facts:\n%s", part, facts)
		}
	}
	if !strings.HasSuffix(facts, "The app's own assessment from these facts: glitch (the report itself must be wrong).") {
		t.Errorf("the assessment must come last:\n%s", facts)
	}
	if explained(t, web, `{"blip": "ship:1"}`); chat.calls != 1 {
		t.Errorf("the same blip cost %d questions to the model", chat.calls)
	}
	code, pair := explained(t, web, `{"a": "ship:1", "b": "ship:2", "started": 0}`)
	if code != 200 || !strings.Contains(factsOf(pair), "still together") || pair["verdict"] != "unclear" || chat.calls != 2 {
		t.Errorf("the encounter: %d %v", code, pair)
	}
	for body, want := range map[string]int{`{"blip": "ship:404"}`: 404, `{"a": "ship:1", "b": "ship:9"}`: 404, `{}`: 422, `{"blip": ""}`: 422,
		`{"a": "ship:1"}`: 422, `{"blip": 7}`: 422, `{"blip": "ship:1", "extra": 1}`: 422, `{"blip": "` + strings.Repeat("x", 41) + `"}`: 422} {
		if code, got := explained(t, web, body); code != want || got["detail"] == nil {
			t.Errorf("%s: %d %v, want %d", body, code, got, want)
		}
	}
	if asked(t, web, "/api/about")["reader"] != "fake-model" {
		t.Error("the page is not told which model reads")
	}
}

func TestWithoutAModelTheReaderSaysSoAndQuestionsAreLimited(t *testing.T) {
	web := newServer(t, twoShips(t))
	code, answer := explained(t, web, `{"blip": "ship:1"}`)
	if code != 503 || !strings.Contains(answer["detail"].(string), "The AI reader is not connected") {
		t.Errorf("%d %v", code, answer)
	}
	if about := asked(t, web, "/api/about"); about["reader"] != nil {
		t.Errorf("about: %v", about)
	}
	last := 0
	for range readingsPerMinute {
		last, _ = explained(t, web, `{"blip": "ship:1"}`)
	}
	if last != 429 {
		t.Errorf("question %d in a minute: %d", readingsPerMinute+1, last)
	}
}

func TestMilitaryBlipsAreNotExplainedToThoseWhoMayNotSeeThem(t *testing.T) {
	config := testConfig(t)
	config.Picture = picture.New(true)
	if err := config.Accounts.Add("boss", "paddle-paddle-1", true); err != nil {
		t.Fatal(err)
	}
	config.Reader, config.RequireAccounts = reader.New(&cannedChat{}), true
	config.Tracker = encounters.NewTracker(func(lat, lon float64) float64 { return 10 })
	one, slow := 1.0, 0.0
	grey := picture.Blip{ID: "ship:1", Domain: "ship", Name: "GREY", Category: "military", Lat: 60, Lon: 25, SpeedKmh: &one, Course: &slow}
	blue := picture.Blip{ID: "ship:2", Domain: "ship", Name: "BLUE", Category: "cargo", Lat: 60.002, Lon: 25, SpeedKmh: &one, Course: &slow}
	for now := 0.0; now <= 600; now += 60 {
		grey.Time, blue.Time = now, now
		config.Tracker.Update([]picture.Blip{grey, blue}, now)
	}
	web := newServer(t, config)
	visitor, boss := visit(t, web), visit(t, web)
	if boss.login("boss", "paddle-paddle-1").Code != 200 {
		t.Fatal("the admin could not sign in")
	}
	pair := `{"a": "ship:1", "b": "ship:2"}`
	if got := visitor.send("POST", "/api/explain", "json", pair); got.Code != 404 {
		t.Errorf("a visitor was told about a military encounter: %d %s", got.Code, got.Body.String())
	}
	if got := boss.send("POST", "/api/explain", "json", pair); got.Code != 200 || !strings.Contains(got.Body.String(), "GREY") {
		t.Errorf("the admin: %d %s", got.Code, got.Body.String())
	}
}

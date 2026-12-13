package web

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"github.com/Tdude/blipwatch/internal/coast"
	"github.com/Tdude/blipwatch/internal/encounters"
	"github.com/Tdude/blipwatch/internal/flow"
	"io"
	"maps"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	blipwatch "github.com/Tdude/blipwatch"
	"github.com/Tdude/blipwatch/internal/feeds/digitraffic"
	"github.com/Tdude/blipwatch/internal/golden"
	"github.com/Tdude/blipwatch/internal/identity"
	"github.com/Tdude/blipwatch/internal/picture"
	"github.com/Tdude/blipwatch/internal/region"
	"github.com/Tdude/blipwatch/internal/rules"
	"github.com/Tdude/blipwatch/internal/store"
)

func testConfig(t *testing.T) Config {
	t.Helper()
	static, err := blipwatch.Static()
	if err != nil {
		t.Fatal(err)
	}
	return Config{Static: static, Coastline: blipwatch.Coastline, Region: region.Nordics(),
		Sources: []string{digitraffic.Attribution}, Clock: func() float64 { return 1000 }, Picture: picture.New(false),
		Rules: rules.Open(filepath.Join(t.TempDir(), "rules.json"), t.Logf), Accounts: newAccounts(t, store.Memory)}
}

func newAccounts(t *testing.T, path string) *identity.Accounts {
	t.Helper()
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	accounts, err := identity.New(db, identity.MinCost) // the real cost takes a third of a second per password
	if err != nil {
		t.Fatal(err)
	}
	return accounts
}

func newServer(t *testing.T, config Config) http.Handler {
	t.Helper()
	handler, err := New(config)
	if err != nil {
		t.Fatal(err)
	}
	return handler
}

func get(handler http.Handler, address string, headers ...string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodGet, address, nil)
	for i := 0; i+1 < len(headers); i += 2 {
		request.Header.Set(headers[i], headers[i+1])
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

func decode(t *testing.T, text []byte) any {
	t.Helper()
	var value any
	if err := json.Unmarshal(text, &value); err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	return value
}

func TestPagesAndAbout(t *testing.T) {
	web := newServer(t, testConfig(t))
	if page := get(web, "/"); page.Code != 200 || !strings.Contains(page.Body.String(), "blipwatch") ||
		!strings.Contains(page.Body.String(), "<canvas") {
		t.Errorf("the page: %d", page.Code)
	}
	if script := get(web, "/static/app.js"); script.Code != 200 {
		t.Errorf("app.js: %d", script.Code)
	}
	var coastline struct {
		Lines []any `json:"lines"`
	}
	if err := json.Unmarshal(get(web, "/api/coastline").Body.Bytes(), &coastline); err != nil || len(coastline.Lines) <= 100 {
		t.Errorf("coastline: %d lines, %v", len(coastline.Lines), err)
	}
}

func TestAnswersMatchThePythonVersion(t *testing.T) {
	web := newServer(t, testConfig(t))
	for name, address := range map[string]string{"about": "/api/about", "rules": "/api/rules"} {
		var want any
		if err := golden.Answer(name, &want); err != nil {
			t.Fatal(err)
		}
		if got := decode(t, get(web, address).Body.Bytes()); !reflect.DeepEqual(got, want) {
			t.Errorf("%s differs from the recorded answer:\n got %v\nwant %v", address, got, want)
		}
	}
}

func TestHeadersMatchThePythonVersion(t *testing.T) {
	web := newServer(t, testConfig(t))
	var recorded map[string]map[string]string
	if err := golden.Answer("headers", &recorded); err != nil {
		t.Fatal(err)
	}
	for address, headers := range recorded {
		response := get(web, address)
		for name, want := range headers {
			if got := response.Header().Get(name); got != want {
				t.Errorf("%s %s: got %q, want %q", address, name, got, want)
			}
		}
	}
}

func TestEmptyMapUntilAFeedIsConnected(t *testing.T) {
	web := newServer(t, testConfig(t))
	var blips struct {
		Time  float64 `json:"time"`
		Blips []any   `json:"blips"`
	}
	if err := json.Unmarshal(get(web, "/api/blips").Body.Bytes(), &blips); err != nil {
		t.Fatal(err)
	}
	if blips.Time != 1000 || blips.Blips == nil || len(blips.Blips) != 0 {
		t.Errorf("got %+v", blips)
	}
}

func TestOnlyNamedSitesMayFrameThePage(t *testing.T) {
	cases := map[string]string{
		"": "frame-ancestors 'self'",
		"https://idunworks.com http://localhost:5471":          "frame-ancestors 'self' https://idunworks.com http://localhost:5471",
		"http://evil.example *  https://ok.example;script-src": "frame-ancestors 'self'",
	}
	for setting, want := range cases {
		if got, _ := FramingPolicy(setting); got != want {
			t.Errorf("FramingPolicy(%q) = %q, want %q", setting, got, want)
		}
	}
	if _, refused := FramingPolicy("http://evil.example * https://ok.example"); refused != 2 {
		t.Errorf("refused %d values, want 2", refused)
	}
	config := testConfig(t)
	config.FrameAncestors = "https://idunworks.com"
	web := newServer(t, config)
	policy := get(web, "/?embed=1").Header().Get("Content-Security-Policy")
	if !strings.HasSuffix(policy, "frame-ancestors 'self' https://idunworks.com") ||
		!strings.HasPrefix(policy, "default-src 'self'; script-src 'self'; object-src 'none'; base-uri 'none'; ") {
		t.Errorf("policy: %q", policy)
	}
	for _, address := range []string{"/api/about", "/static/app.js", "/api/nothing-here"} { // every answer, errors included
		response := get(web, address)
		if response.Header().Get("Content-Security-Policy") != policy || response.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s lacks the safety headers", address)
		}
	}
}

func TestLinkPreviewTagsOnlyWhenThePublicAddressIsSet(t *testing.T) {
	for _, image := range []string{"", "https://a.example/x.png"} {
		if tags, err := ShareTags("", image); tags != "" || err != nil {
			t.Errorf("no public address, image %q: %q, %v", image, tags, err)
		}
	}
	tags, err := ShareTags("https://blips.example/", "https://a.example/card.png")
	if err != nil {
		t.Fatal(err)
	}
	for _, wanted := range []string{`property="og:url" content="https://blips.example/"`,
		`property="og:image" content="https://a.example/card.png"`, `property="og:title" content="blipwatch"`,
		`name="twitter:card" content="summary_large_image"`} {
		if !strings.Contains(tags, wanted) {
			t.Errorf("tags lack %s", wanted)
		}
	}
	if plain, _ := ShareTags("https://blips.example/", ""); strings.Contains(plain, "og:image") {
		t.Error("a picture tag without a picture")
	}
	for _, bad := range []string{"http://blips.example/", `https://x.example/"><script>`, "javascript:alert(1)"} {
		if _, err := ShareTags(bad, ""); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	config := testConfig(t)
	config.HeadTags = tags
	page := get(newServer(t, config), "/")
	text := page.Body.String()
	if !strings.HasPrefix(page.Header().Get("Content-Type"), "text/html") || page.Header().Get("Cache-Control") != "no-cache" {
		t.Errorf("page headers: %v", page.Header())
	}
	if !strings.Contains(text, tags) || strings.Index(text, "og:image") > strings.Index(text, "</head>") || !strings.Contains(text, "<canvas") {
		t.Error("the tags are not in the page's head")
	}
	if plain := get(newServer(t, testConfig(t)), "/").Body.String(); strings.Contains(plain, "og:") {
		t.Error("tags without a public address")
	}
}

func TestUnknownAddressesAreRefusedAsThePageExpects(t *testing.T) {
	web := newServer(t, testConfig(t))
	for _, address := range []string{"/api/nothing-here", "/static/none.js", "/static/", "/static/../../go.mod", "/index.html"} {
		response := get(web, address)
		if response.Code != 404 && response.Code/100 != 3 { // a path with ".." is first sent to its tidy form
			t.Errorf("%s: %d", address, response.Code)
		}
		if strings.Contains(response.Body.String(), "module github.com") {
			t.Errorf("%s gave a file from outside the page's folder", address)
		}
	}
	var body map[string]string
	if err := json.Unmarshal(get(web, "/api/nothing-here").Body.Bytes(), &body); err != nil || body["detail"] != "Not Found" {
		t.Errorf("error body: %v %v", body, err)
	}
}

func TestUnchangedFilesAreNotSentAgain(t *testing.T) {
	web := newServer(t, testConfig(t))
	first := get(web, "/static/app.js")
	tag := first.Header().Get("ETag")
	if tag == "" {
		t.Fatal("no tag")
	}
	if again := get(web, "/static/app.js", "If-None-Match", tag); again.Code != 304 || again.Body.Len() != 0 {
		t.Errorf("same tag: %d with %d bytes", again.Code, again.Body.Len())
	}
	if other := get(web, "/static/app.js", "If-None-Match", `"something-else"`); other.Code != 200 {
		t.Errorf("another tag: %d", other.Code)
	}
}

func TestLargeAnswersAreCompressedWhenAsked(t *testing.T) {
	web := newServer(t, testConfig(t))
	plain := get(web, "/api/coastline")
	packed := get(web, "/api/coastline", "Accept-Encoding", "br, gzip")
	if plain.Header().Get("Content-Encoding") != "" || packed.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("encodings: %q and %q", plain.Header().Get("Content-Encoding"), packed.Header().Get("Content-Encoding"))
	}
	if packed.Body.Len() >= plain.Body.Len()/2 {
		t.Errorf("compressed to %d of %d bytes", packed.Body.Len(), plain.Body.Len())
	}
	reader, err := gzip.NewReader(packed.Body)
	if err != nil {
		t.Fatal(err)
	}
	opened, err := io.ReadAll(reader)
	if err != nil || !bytes.Equal(opened, plain.Body.Bytes()) {
		t.Errorf("the compressed answer does not open to the plain one: %v", err)
	}
	if refused := get(web, "/api/coastline", "Accept-Encoding", "gzip;q=0"); refused.Header().Get("Content-Encoding") != "" {
		t.Error("compressed for a browser that refused it")
	}
}

func TestNewRefusesWhatItCannotServe(t *testing.T) {
	if _, err := New(Config{}); err == nil {
		t.Error("no files and no clock were accepted")
	}
}

func byID(rows any, id func(map[string]any) string) map[string]map[string]any {
	found := map[string]map[string]any{}
	list, _ := rows.([]any)
	for _, row := range list {
		found[id(row.(map[string]any))] = row.(map[string]any)
	}
	return found
}

func sameRows(t *testing.T, what string, got, want any, id func(map[string]any) string) {
	t.Helper()
	gotRows, wantRows := byID(got, id), byID(want, id)
	if len(gotRows) != len(wantRows) {
		t.Errorf("%s: %d rows, want %d", what, len(gotRows), len(wantRows))
	}
	for key, wanted := range wantRows {
		if !reflect.DeepEqual(gotRows[key], wanted) {
			t.Errorf("%s %s differs:\n got %v\nwant %v", what, key, gotRows[key], wanted)
		}
	}
}

func blipID(row map[string]any) string { return row["id"].(string) }

func pairID(row map[string]any) string {
	return row["a"].(map[string]any)["id"].(string) + "+" + row["b"].(map[string]any)["id"].(string)
}

// replayed is the app after the invented half hour, fed as scripts/record_answers.py feeds the
// Python version: every line to the picture and the flow grid, and a look for encounters every 15 s.
func replayed(t *testing.T) http.Handler {
	t.Helper()
	records, err := golden.Input()
	if err != nil {
		t.Fatal(err)
	}
	var blips map[string]any
	if err := golden.Answer("blips", &blips); err != nil {
		t.Fatal(err)
	}
	shore, err := coast.Parse(blipwatch.Coastline)
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(store.Memory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	config, events := testConfig(t), encounters.NewEvents(db)
	config.Flow, config.Tracker, config.Events = flow.New(), encounters.NewTracker(shore.Capped), events
	now := blips["time"].(float64)
	config.Clock = func() float64 { return now }
	const checkEvery = 15
	checked := records[0].Received
	for _, record := range records {
		for record.Received-checked >= checkEvery {
			checked += checkEvery
			for _, ended := range config.Tracker.Update(config.Picture.Snapshot(checked), checked) {
				if err := events.Add(ended); err != nil {
					t.Fatal(err)
				}
			}
		}
		if record.MMSI != nil && (record.Kind == golden.Location || record.Kind == golden.Metadata) {
			digitraffic.Apply(config.Picture, fmt.Sprintf("vessels-v2/%d/%s", *record.MMSI, record.Kind), record.Data, config.Flow)
		}
	}
	return newServer(t, config)
}

func recorded(t *testing.T, name string) map[string]any {
	t.Helper()
	var want map[string]any
	if err := golden.Answer(name, &want); err != nil {
		t.Fatal(err)
	}
	return want
}

func asked(t *testing.T, web http.Handler, path string) map[string]any {
	t.Helper()
	response := get(web, path)
	if response.Code != 200 {
		t.Fatalf("%s: %d %s", path, response.Code, response.Body.String())
	}
	return decode(t, response.Body.Bytes()).(map[string]any)
}

// without compares everything in two answers except the named lists, which are compared by id.
func without(answer map[string]any, lists ...string) map[string]any {
	rest := maps.Clone(answer)
	for _, name := range lists {
		delete(rest, name)
	}
	return rest
}

// sameFlow compares two flow answers. Everything must be equal, except that a mean speed may differ
// by 0.1 km/h: Go's cosine and the C one Python uses disagree in the last bit now and then (cos of
// 300 degrees is 0.5 here and 0.5000000000000001 there), and 11.1 km/h on that course is 5.55 north,
// right on a rounding edge.
func sameFlow(got, want map[string]any) bool {
	gotRows, _ := got["moving"].([]any)
	wantRows, _ := want["moving"].([]any)
	if len(gotRows) != len(wantRows) || !reflect.DeepEqual(without(got, "moving"), without(want, "moving")) {
		return false
	}
	const east, north, edge = 4, 5, 0.1000001
	for at := range wantRows {
		g, w := gotRows[at].([]any), wantRows[at].([]any)
		if len(g) != len(w) {
			return false
		}
		for column := range w {
			speed := column == east || column == north
			if (speed && math.Abs(g[column].(float64)-w[column].(float64)) > edge) || (!speed && g[column] != w[column]) {
				return false
			}
		}
	}
	return true
}

func TestEveryAnswerMatchesThePythonVersionForTheInventedHalfHour(t *testing.T) {
	web := replayed(t)
	got, want := asked(t, web, "/api/blips"), recorded(t, "blips")
	if got["time"] != want["time"] {
		t.Errorf("time: %v, want %v", got["time"], want["time"])
	}
	sameRows(t, "blip", got["blips"], want["blips"], blipID)

	got, want = asked(t, web, "/api/encounters"), recorded(t, "encounters")
	if len(want["ongoing"].([]any)) == 0 || len(want["recent"].([]any)) == 0 {
		t.Fatal("the recorded answers hold no encounters to compare with")
	}
	sameRows(t, "ongoing encounter", got["ongoing"], want["ongoing"], pairID)
	sameRows(t, "ended encounter", got["recent"], want["recent"], pairID)
	if !reflect.DeepEqual(without(got, "ongoing", "recent"), without(want, "ongoing", "recent")) {
		t.Errorf("encounters: %v, want %v", without(got, "ongoing", "recent"), without(want, "ongoing", "recent"))
	}

	if got, want = asked(t, web, "/api/destinations"), recorded(t, "destinations"); !reflect.DeepEqual(got, want) {
		t.Errorf("destinations:\n got %v\nwant %v", got, want)
	}

	for name, path := range map[string]string{"flow_all": "/api/flow", "flow_cargo": "/api/flow?group=cargo",
		"flow_tanker": "/api/flow?group=tanker", "flow_passenger": "/api/flow?group=passenger", "flow_other": "/api/flow?group=other"} {
		if got, want = asked(t, web, path), recorded(t, name); !sameFlow(got, want) { // the rows in the same order too
			t.Errorf("%s:\n got %v\nwant %v", name, got, want)
		}
	}
	if all := asked(t, web, "/api/flow?group=all"); !reflect.DeepEqual(all, asked(t, web, "/api/flow")) {
		t.Error("group=all is not the same as no group")
	}
}

func TestFlowRefusesAnUnknownGroupAndWorksEmpty(t *testing.T) {
	web := newServer(t, testConfig(t))
	if refused := get(web, "/api/flow?group=spaceship"); refused.Code != 422 ||
		!strings.Contains(refused.Body.String(), "group must be 'all' or one of cargo, tanker, passenger, other") {
		t.Errorf("an unknown group: %d %s", refused.Code, refused.Body.String())
	}
	empty := asked(t, web, "/api/flow")
	if empty["positions"] != 0.0 || empty["since"] != nil || len(empty["moving"].([]any)) != 0 || empty["dwell"] == nil {
		t.Errorf("an empty grid: %v", empty)
	}
	nothing := asked(t, web, "/api/encounters")
	if nothing["ongoing"] == nil || nothing["recent"] == nil || nothing["nearest_helicopter"] != nil {
		t.Errorf("no tracker: %v", nothing)
	}
}

func TestDestinationTravelsFromTheFeedToThePage(t *testing.T) {
	config := testConfig(t)
	digitraffic.ApplyVessels(config.Picture, []any{map[string]any{"mmsi": json.Number("1"), "name": "BALTIC",
		"shipType": json.Number("70"), "destination": "DE TRV"}})
	digitraffic.Apply(config.Picture, "vessels-v2/1/location", []byte(`{"lat": 60.0, "lon": 25.0, "sog": 5, "time": 990}`), nil)
	web := newServer(t, config)
	blip := asked(t, web, "/api/blips")["blips"].([]any)[0].(map[string]any)
	if blip["destination"] != "DE TRV" || blip["bound_for"] != "DE" {
		t.Errorf("blip: %v", blip)
	}
	if first := asked(t, web, "/api/destinations")["countries"].([]any)[0].(map[string]any); first["name"] != "Germany" {
		t.Errorf("destinations: %v", first)
	}
	digitraffic.Apply(config.Picture, "vessels-v2/1/metadata", []byte(`{"name": "BALTIC", "type": 70, "destination": "GDANSK"}`), nil)
	if blip := asked(t, web, "/api/blips")["blips"].([]any)[0].(map[string]any); blip["bound_for"] != "PL" {
		t.Errorf("after new metadata: %v", blip)
	}
}

func TestMilitaryEncountersAreForAdminsOnly(t *testing.T) {
	config := testConfig(t)
	config.Picture = picture.New(true)
	config.Tracker = encounters.NewTracker(func(lat, lon float64) float64 { return 10 })
	one, slow := 1.0, 0.0
	for now := 0.0; now <= 600; now += 60 {
		config.Tracker.Update([]picture.Blip{
			{ID: "ship:1", Domain: "ship", Name: "GREY", Category: "military", Lat: 60, Lon: 25, SpeedKmh: &one, Course: &slow, Time: now},
			{ID: "ship:2", Domain: "ship", Name: "BLUE", Category: "cargo", Lat: 60.002, Lon: 25, SpeedKmh: &one, Course: &slow, Time: now}}, now)
	}
	web := newServer(t, config)
	if open := asked(t, web, "/api/encounters")["ongoing"].([]any); len(open) != 1 { // no accounts: everyone sees everything
		t.Errorf("open mode: %v", open)
	}
	if err := config.Accounts.Add("anna", "correct-horse-battery", false); err != nil {
		t.Fatal(err)
	}
	if visitor := asked(t, web, "/api/encounters")["ongoing"].([]any); len(visitor) != 0 {
		t.Errorf("a visitor sees a military encounter: %v", visitor)
	}
}

func TestALargeListOfBlipsIsCompressedWhenAsked(t *testing.T) {
	config := testConfig(t)
	for mmsi := 1; mmsi <= 50; mmsi++ {
		digitraffic.Apply(config.Picture, fmt.Sprintf("vessels-v2/%d/metadata", mmsi), []byte(`{"name": "SHIP", "type": 70}`), nil)
		digitraffic.Apply(config.Picture, fmt.Sprintf("vessels-v2/%d/location", mmsi), []byte(`{"lat": 60, "lon": 25, "time": 990}`), nil)
	}
	web := newServer(t, config)
	plain, packed := get(web, "/api/blips"), get(web, "/api/blips", "Accept-Encoding", "gzip")
	if plain.Header().Get("Content-Encoding") != "" || packed.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("encodings: %q and %q", plain.Header().Get("Content-Encoding"), packed.Header().Get("Content-Encoding"))
	}
	reader, err := gzip.NewReader(packed.Body)
	if err != nil {
		t.Fatal(err)
	}
	if opened, err := io.ReadAll(reader); err != nil || !bytes.Equal(opened, plain.Body.Bytes()) {
		t.Errorf("the compressed answer does not open to the plain one: %v", err)
	}
	if small := get(web, "/api/about", "Accept-Encoding", "gzip"); small.Header().Get("Content-Encoding") != "" {
		t.Error("a small answer was compressed")
	}
}

func put(handler http.Handler, address, contentType, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPut, address, strings.NewReader(body))
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

func ruleIDs(t *testing.T, web http.Handler) []string {
	t.Helper()
	var answer struct {
		Rules []rules.Rule `json:"rules"`
	}
	if err := json.Unmarshal(get(web, "/api/rules").Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for _, rule := range answer.Rules {
		ids = append(ids, rule.ID)
	}
	return ids
}

func TestBlipsCarryFlagsFromTheRules(t *testing.T) {
	config := testConfig(t)
	for mmsi, ship := range map[string][2]string{"1": {"FAST", "80.0"}, "2": {"SLOW", "5.0"}} {
		digitraffic.Apply(config.Picture, "vessels-v2/"+mmsi+"/metadata", []byte(`{"name": "`+ship[0]+`", "type": 70}`), nil)
		digitraffic.Apply(config.Picture, "vessels-v2/"+mmsi+"/location", []byte(`{"lat": 60, "lon": 25, "sog": `+ship[1]+`, "cog": 10, "time": 990}`), nil)
	}
	var answer struct {
		Blips []struct {
			Name  string   `json:"name"`
			Flags []string `json:"flags"`
		} `json:"blips"`
	}
	if err := json.Unmarshal(get(newServer(t, config), "/api/blips").Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	flags := map[string][]string{}
	for _, blip := range answer.Blips {
		flags[blip.Name] = blip.Flags
	}
	if !reflect.DeepEqual(flags, map[string][]string{"FAST": {"too-fast"}, "SLOW": {}}) {
		t.Errorf("flags: %v", flags)
	}
}

func TestRulesRoundTripAndValidation(t *testing.T) {
	config := testConfig(t)
	path := filepath.Join(t.TempDir(), "rules.json")
	config.Rules = rules.Open(path, t.Logf)
	web := newServer(t, config)
	if ids := ruleIDs(t, web); !reflect.DeepEqual(ids, []string{"too-fast", "gone-quiet", "faster-than-sound", "met-at-sea", "helicopter-visit", "my-granny"}) {
		t.Errorf("the rules at the start: %v", ids)
	}
	bike := `{"id": "bike", "label": "On a car", "applies_to": "all", "kind": "faster_than", "value": 60}`
	saved := put(web, "/api/rules", "application/json", `{"rules": [`+bike+`]}`)
	if saved.Code != 200 || !strings.Contains(saved.Body.String(), `"label":"On a car"`) {
		t.Fatalf("saving: %d %s", saved.Code, saved.Body)
	}
	refused := map[string]string{
		"a rule without what its kind needs": `{"rules": [{"id": "bike", "label": "On a car", "kind": "inside"}]}`,
		"the same id twice":                  `{"rules": [` + bike + `, ` + bike + `]}`,
		"not JSON":                           `rules=bike`,
	}
	for what, body := range refused {
		answer := put(web, "/api/rules", "application/json", body)
		var said map[string]string
		if err := json.Unmarshal(answer.Body.Bytes(), &said); answer.Code != 422 || err != nil || said["detail"] == "" {
			t.Errorf("%s: %d %s", what, answer.Code, answer.Body)
		}
	}
	for _, kind := range []string{"", "text/plain", "application/x-www-form-urlencoded"} { // a form on another site cannot change the rules
		if answer := put(web, "/api/rules", kind, `{"rules": []}`); answer.Code != 415 {
			t.Errorf("content type %q: %d", kind, answer.Code)
		}
	}
	if answer := put(web, "/api/rules", "application/json", `{"rules": [], "pad": "`+strings.Repeat("x", 300<<10)+`"}`); answer.Code != 413 {
		t.Errorf("an oversized body: %d", answer.Code)
	}
	if ids := ruleIDs(t, web); !reflect.DeepEqual(ids, []string{"bike"}) { // a rejected change leaves the rules alone
		t.Errorf("after the refusals: %v", ids)
	}
	config.Rules = rules.Open(path, t.Logf) // as after a restart: read from the file again
	if ids := ruleIDs(t, newServer(t, config)); !reflect.DeepEqual(ids, []string{"bike"}) {
		t.Errorf("after a restart: %v", ids)
	}
}

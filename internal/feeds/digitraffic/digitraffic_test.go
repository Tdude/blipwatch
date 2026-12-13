package digitraffic

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Tdude/blipwatch/internal/picture"
)

func TestParseTopic(t *testing.T) {
	if mmsi, kind, hasVessel, ok := ParseTopic("vessels-v2/230151360/location"); !ok || !hasVessel || mmsi != 230151360 || kind != Location {
		t.Errorf("location: %d %q %v %v", mmsi, kind, hasVessel, ok)
	}
	if mmsi, kind, _, ok := ParseTopic("vessels-v2/230201420/metadata"); !ok || mmsi != 230201420 || kind != Metadata {
		t.Errorf("metadata: %d %q %v", mmsi, kind, ok)
	}
	if _, kind, hasVessel, ok := ParseTopic("vessels-v2/status"); !ok || hasVessel || kind != Status {
		t.Errorf("status: %q %v %v", kind, hasVessel, ok)
	}
	for _, unknown := range []string{"vessels-v2/abc/location", "vessels-v2/230151360/locations", "other/1/location",
		"vessels-v2", "vessels-v2//location", "vessels-v2/-1/location", "vessels-v2/99999999999999999999999/location", ""} {
		if _, _, _, ok := ParseTopic(unknown); ok {
			t.Errorf("%q was accepted", unknown)
		}
	}
}

func decode(t *testing.T, text string, into any) {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader([]byte(text)))
	decoder.UseNumber()
	if err := decoder.Decode(into); err != nil {
		t.Fatal(err)
	}
}

func TestSeedRowsStreamMessagesAndBadOnes(t *testing.T) {
	p := picture.New(false)
	var vessels []any
	decode(t, `[{"mmsi": 1, "name": "FAST", "shipType": 70}, {"mmsi": 2, "name": "SLOW", "shipType": 80},
		{"mmsi": 3, "name": "GREY", "shipType": 35}, {"mmsi": 5, "name": "A", "shipType": 60}, "junk", {"name": "NOBODY"}]`, &vessels)
	if usable := ApplyVessels(p, vessels); usable != 4 {
		t.Errorf("%d usable vessels, want 4", usable)
	}
	for mmsi, sog := range map[string]string{"1": "80.0", "2": "5.0", "3": "5.0"} {
		Apply(p, "vessels-v2/"+mmsi+"/location", []byte(`{"lat": 60, "lon": 25, "sog": `+sog+`, "cog": 10, "time": 990}`), nil)
	}
	var collection map[string]any
	decode(t, `{"features": [{"mmsi": 5, "geometry": {"coordinates": [25.5, 60.5]},
		"properties": {"sog": 10.0, "cog": 90, "timestampExternal": 995000}}, {"mmsi": 6}, null]}`, &collection)
	if usable := ApplyLocations(p, collection); usable != 1 {
		t.Errorf("%d usable locations, want 1", usable)
	}
	Apply(p, "vessels-v2/5/location", []byte("not json"), nil)
	Apply(p, "vessels-v2/5/location", []byte("[1, 2]"), nil)
	Apply(p, "vessels-v2/status", []byte("{}"), nil)
	Apply(p, "somewhere/else", []byte("{}"), nil)

	shown := map[string]picture.Blip{}
	for _, blip := range p.Snapshot(1000) {
		shown[blip.Name] = blip
	}
	if len(shown) != 3 || shown["GREY"].ID != "" { // the military vessel is not in the picture
		t.Fatalf("shown: %v", shown)
	}
	a := shown["A"]
	if a.Lat != 60.5 || a.Lon != 25.5 || *a.SpeedKmh != 18.5 || a.Category != "passenger" || a.Time != 995 {
		t.Errorf("the seeded ship: %+v", a)
	}
	if *shown["FAST"].SpeedKmh != 148.2 {
		t.Errorf("FAST: %v km/h", *shown["FAST"].SpeedKmh)
	}
}

func TestMetadataFromTheStream(t *testing.T) {
	p := picture.New(false)
	Apply(p, "vessels-v2/9/metadata", []byte(`{"name": " NOVAM ", "type": 80, "destination": " HAMBURG "}`), nil)
	Apply(p, "vessels-v2/9/location", []byte(`{"lat": 60, "lon": 25, "time": 990}`), nil)
	shown := p.Snapshot(1000)
	if len(shown) != 1 || shown[0].Name != "NOVAM" || shown[0].Category != "tanker" || shown[0].Destination != "HAMBURG" {
		t.Errorf("got %+v", shown)
	}
}

type rewrite struct{ to string }

func (r rewrite) RoundTrip(request *http.Request) (*http.Response, error) {
	copied := request.Clone(request.Context())
	copied.URL.Scheme, copied.URL.Host = "http", r.to
	return http.DefaultTransport.RoundTrip(copied)
}

func TestSeedAsksBothAddressesAndSaysWhenTheServiceFails(t *testing.T) {
	var users []string
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		users = append(users, r.Header.Get("Digitraffic-User"))
		switch {
		case strings.HasSuffix(r.URL.Path, "/vessels"):
			w.Write([]byte(`[{"mmsi": 5, "name": "A", "shipType": 60}]`))
		case strings.HasSuffix(r.URL.Path, "/locations"):
			w.Write([]byte(`{"features": [{"mmsi": 5, "geometry": {"coordinates": [25.5, 60.5]}, "properties": {"timestampExternal": 995000}}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer service.Close()
	client := &http.Client{Transport: rewrite{to: strings.TrimPrefix(service.URL, "http://")}}
	p := picture.New(false)
	vessels, positions, err := Seed(context.Background(), client, p, "tester/1")
	if err != nil || vessels != 1 || positions != 1 || len(p.Snapshot(1000)) != 1 {
		t.Errorf("seed: %d vessels, %d positions, %v", vessels, positions, err)
	}
	if len(users) != 2 || users[0] != "tester/1" {
		t.Errorf("the user header: %v", users)
	}

	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	defer broken.Close()
	client = &http.Client{Transport: rewrite{to: strings.TrimPrefix(broken.URL, "http://")}}
	if _, _, err := Seed(context.Background(), client, picture.New(false), "tester/1"); err == nil {
		t.Error("a failing service was not reported")
	}
}

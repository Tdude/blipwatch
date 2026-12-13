package weather

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func num(v float64) *float64 { return &v }

func hour(wind, gust, wave, water float64) Hour {
	return Hour{Wind: num(wind), Gust: num(gust), Wave: num(wave), Water: num(water)}
}

var calm = hour(3, 5, 0.3, 12)

func TestVerdictJudgesEachValueAgainstItsLimit(t *testing.T) {
	limits := Limits{Wind: 8, Gust: 12, Wave: 1.0, Water: 3}
	if level, reasons := Verdict(calm, limits); level != Go || len(reasons) != 0 || reasons == nil {
		t.Errorf("calm: %s %v", level, reasons)
	}
	level, reasons := Verdict(hour(9.5, 11, 0.3, 12), limits) // the near-limit gusts are not the reason
	if level != No || !reflect.DeepEqual(reasons, []string{"wind 9.5 m/s, over your limit of 8"}) {
		t.Errorf("windy: %s %v", level, reasons)
	}
	if level, reasons := Verdict(hour(7, 5, 0.3, 12), limits); level != Careful || !strings.Contains(reasons[0], "close to your limit") {
		t.Errorf("near the limit: %s %v", level, reasons)
	}
	for want, h := range map[string]Hour{No: hour(2, 3, 0.2, 2.0), Careful: hour(2, 3, 0.2, 4.5)} {
		if level, _ := Verdict(h, limits); level != want {
			t.Errorf("cold water: %s, want %s", level, want)
		}
	}
	if level, reasons := Verdict(hour(2, 3, 1.4, 12), limits); level != No || reasons[0] != "waves 1.4 m, over your limit of 1" {
		t.Errorf("waves: %s %v", level, reasons)
	}
}

func TestMissingValuesAreSaidNotGuessed(t *testing.T) {
	if level, _ := Verdict(Hour{}, DefaultLimits()); level != Unknown {
		t.Errorf("no wind: %s", level)
	}
	level, reasons := Verdict(Hour{Wind: num(2), Gust: num(3)}, DefaultLimits())
	if level != Go || !reflect.DeepEqual(reasons, []string{"no wave forecast here (too close to land for the model)"}) {
		t.Errorf("no waves: %s %v", level, reasons)
	}
}

func TestOutlookFindsTheWorstHourAhead(t *testing.T) {
	storm := hour(14, 20, 0.3, 12)
	storm.Time = 7200
	out := Judge([]Hour{calm, calm, storm, calm}, DefaultLimits())
	if out.Level != Go || out.Later.Level != No || out.Later.Time != 7200 || out.Now == nil {
		t.Errorf("outlook: %+v %+v", out, out.Later)
	}
	if empty := Judge(nil, DefaultLimits()); empty.Level != Unknown || empty.Now != nil || empty.Later != nil {
		t.Errorf("no hours: %+v", empty)
	}
	if alone := Judge([]Hour{calm}, DefaultLimits()); alone.Later != nil {
		t.Error("one hour has no later")
	}
}

// fake is a stand-in for both Open-Meteo addresses.
type fake struct {
	mu        sync.Mutex
	asked     []string
	seaStatus int
}

func (f *fake) start(t *testing.T) *OpenMeteo {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.asked = append(f.asked, r.URL.Path+"?"+r.URL.RawQuery)
		places, value := strings.Count(r.URL.Query().Get("latitude"), ",")+1, 6.0
		if r.URL.Path == "/sea" {
			value = 0.5
			if f.seaStatus != 0 {
				http.Error(w, "no", f.seaStatus)
				return
			}
		}
		fields := []string{`"time": [1000, 4600]`}
		for _, field := range strings.Split(r.URL.Query().Get("hourly"), ",") {
			fields = append(fields, fmt.Sprintf(`"%s": [%v, %v]`, field, value, value+1))
		}
		place := `{"hourly": {` + strings.Join(fields, ", ") + `}}`
		if places == 1 {
			fmt.Fprint(w, place) // one place comes back bare
			return
		}
		fmt.Fprint(w, "["+strings.TrimSuffix(strings.Repeat(place+",", places), ",")+"]")
	}))
	t.Cleanup(server.Close)
	return &OpenMeteo{AirURL: server.URL + "/air", MarineURL: server.URL + "/sea"}
}

func TestOpenMeteoReadsSeveralPlacesInTwoRequests(t *testing.T) {
	f := &fake{}
	source, answered := f.start(t), 0
	source.Asked = func(ok bool) {
		if ok {
			answered++
		}
	}
	hours, err := source.Hours(context.Background(), []Point{{59.0, 18.0}, {60.0, 5.0}})
	if err != nil || len(hours) != 2 || len(f.asked) != 2 || answered != 2 {
		t.Fatalf("hours %v, err %v, asked %v", hours, err, f.asked)
	}
	for _, part := range []string{"wind_speed_unit=ms", "latitude=59.000%2C60.000", "longitude=18.000%2C5.000", "forecast_hours=12",
		"timeformat=unixtime", "timezone=UTC"} {
		if !strings.Contains(f.asked[0], part) {
			t.Errorf("the air question lacks %s: %s", part, f.asked[0])
		}
	}
	want := Hour{Time: 1000, Wind: num(6), Gust: num(6), WindFrom: num(6), Air: num(6), Wave: num(0.5), WavePeriod: num(0.5),
		WaveFrom: num(0.5), Water: num(0.5), SeaLevel: num(0.5)}
	if !reflect.DeepEqual(hours[0][0], want) {
		t.Errorf("first hour: %+v", hours[0][0])
	}
	one, err := source.Hours(context.Background(), []Point{{59.0, 18.0}})
	if err != nil || *one[0][1].Wind != 7 {
		t.Errorf("one place: %v %v", one, err)
	}
	if none, err := source.Hours(context.Background(), nil); err != nil || none != nil || len(f.asked) != 4 {
		t.Error("no places still asked the source")
	}
}

func TestWindSurvivesAFailedSeaAnswerAndBadDataIsRefused(t *testing.T) {
	source := (&fake{seaStatus: 500}).start(t)
	hours, err := source.Hours(context.Background(), []Point{{59.0, 18.0}})
	if err != nil || *hours[0][0].Wind != 6 || hours[0][0].Wave != nil {
		t.Errorf("without the sea: %+v %v", hours, err)
	}
	if got := ParsePlace(nil, map[string]any{"hourly": map[string]any{"time": "soon"}}); len(got) != 0 {
		t.Errorf("times that are no list: %v", got)
	}
	down := &OpenMeteo{AirURL: "http://127.0.0.1:1/air", MarineURL: "http://127.0.0.1:1/sea"}
	if _, err := down.Hours(context.Background(), []Point{{59.0, 18.0}}); err == nil || err.Error() != "weather source unreachable" {
		t.Errorf("nothing listening: %v", err)
	}
	limited := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "slow down", 429) }))
	defer limited.Close()
	if _, err := (&OpenMeteo{AirURL: limited.URL, MarineURL: limited.URL}).Hours(context.Background(), []Point{{59, 18}}); err == nil ||
		err.Error() != "weather source answered 429" {
		t.Errorf("a refusal: %v", err)
	}
}

// counted is a source that counts, can fail, and can be slow.
type counted struct {
	mu    sync.Mutex
	calls []int
	fail  bool
	wait  chan struct{}
}

func (c *counted) Hours(ctx context.Context, points []Point) ([][]Hour, error) {
	if c.wait != nil {
		<-c.wait
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.fail {
		return nil, errors.New("down")
	}
	c.calls = append(c.calls, len(points))
	hours := make([][]Hour, len(points))
	for at := range hours {
		hours[at] = []Hour{calm}
	}
	return hours, nil
}

func TestAnswersAreKeptAndAnOldOneBeatsNone(t *testing.T) {
	source, now := &counted{}, 0.0
	weather := New(source, func() float64 { return now })
	fetched, hours, err := weather.Spots(context.Background())
	weather.Spots(context.Background())
	if err != nil || fetched != 0 || len(hours) != len(Spots()) || !reflect.DeepEqual(source.calls, []int{len(Spots())}) {
		t.Fatalf("spots: %v %v, calls %v", fetched, err, source.calls)
	}
	at, _, _, err := weather.At(context.Background(), 59.012, 18.021)
	weather.At(context.Background(), 59.02, 18.01)
	if err != nil || at != (Point{59.0, 18.0}) || len(source.calls) != 2 { // nearby clicks share one answer
		t.Errorf("point: %+v %v, calls %v", at, err, source.calls)
	}
	now, source.fail = 5000, true
	if fetched, _, err := weather.Spots(context.Background()); err != nil || fetched != 0 {
		t.Errorf("the source is down: the old spots should still be shown (%v, %v)", fetched, err)
	}
	if _, hours, fetched, err := weather.At(context.Background(), 59.0, 18.0); err != nil || len(hours) != 1 || fetched != 0 {
		t.Errorf("the source is down: the old answer for a place should still be shown (%v)", err)
	}
	if _, _, _, err := weather.At(context.Background(), 65.0, 22.0); err == nil {
		t.Error("a place never looked up gave an answer while the source was down")
	}
}

func TestPeopleAskingForTheSameThingAtOnceCauseOneQuestion(t *testing.T) {
	source := &counted{wait: make(chan struct{})}
	weather := New(source, func() float64 { return 0 })
	var asking sync.WaitGroup
	for range 20 {
		asking.Go(func() {
			if _, _, err := weather.Spots(context.Background()); err != nil {
				t.Error(err)
			}
		})
	}
	time.Sleep(20 * time.Millisecond) // let them all start waiting
	close(source.wait)
	asking.Wait()
	if len(source.calls) != 1 {
		t.Errorf("%d questions for 20 people asking at once", len(source.calls))
	}
}

func TestSomeoneWhoLeavesStopsWaitingButTheAnswerIsStillKept(t *testing.T) {
	source := &counted{wait: make(chan struct{})}
	weather := New(source, func() float64 { return 0 })
	ctx, leave := context.WithCancel(context.Background())
	leave()
	if _, _, err := weather.Spots(ctx); err == nil {
		t.Error("someone who left got an answer")
	}
	close(source.wait)
	if _, _, err := weather.Spots(context.Background()); err != nil || len(source.calls) != 1 {
		t.Errorf("after: %v, %d questions", err, len(source.calls))
	}
}

func TestOnlySoManyPlacesAreKept(t *testing.T) {
	source, now := &counted{}, 0.0
	weather := New(source, func() float64 { return now })
	weather.Spots(context.Background())
	for n := range maxPointsKept + 50 {
		now = float64(n)
		weather.At(context.Background(), 55+float64(n%100)*0.05, 10+float64(n/100)*0.05)
	}
	if len(weather.kept) > maxPointsKept+1 {
		t.Errorf("%d answers kept", len(weather.kept))
	}
	if _, known := weather.kept[allSpots]; !known {
		t.Error("the spots were forgotten to make room")
	}
}

func TestRegionKeepsLookupsToNorthernEurope(t *testing.T) {
	if !InRegion(59.3, 18.1) || InRegion(35.0, 18.0) || InRegion(59.0, -40.0) {
		t.Error("the region")
	}
	for _, spot := range Spots() {
		if !InRegion(spot.Lat, spot.Lon) {
			t.Errorf("%s is outside the region", spot.Name)
		}
	}
}

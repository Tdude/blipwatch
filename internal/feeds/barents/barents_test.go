package barents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Tdude/blipwatch/internal/flow"
	"github.com/Tdude/blipwatch/internal/picture"
)

const row = `{"mmsi": 257000001, "msgtime": "2026-12-11T18:00:00+00:00", "latitude": 60.4, "longitude": 5.3,
	"speedOverGround": 10.0, "courseOverGround": 180.0, "navigationalStatus": 0, "name": "FJORD", "shipType": 60}`

// changed is the sample row with some fields replaced, as JSON text.
func changed(t *testing.T, changes string) string {
	t.Helper()
	var fields, more map[string]any
	if err := json.Unmarshal([]byte(row), &fields); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(changes), &more); err != nil {
		t.Fatal(err)
	}
	for key, value := range more {
		fields[key] = value
	}
	text, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

func TestRowsBecomeShipsAndBadOnesAreSkipped(t *testing.T) {
	answer := "[" + strings.Join([]string{row, changed(t, `{"mmsi": 2, "latitude": null}`), changed(t, `{"mmsi": 3, "msgtime": "yesterday"}`),
		`"junk"`, changed(t, `{"mmsi": 4, "name": "GREY", "shipType": 35}`),
		changed(t, `{"mmsi": 5, "name": null, "speedOverGround": 102.3, "shipType": null}`)}, ",") + "]"
	rows, err := rowsOf([]byte(answer))
	if err != nil {
		t.Fatal(err)
	}
	p, grid := picture.New(false), flow.New()
	if got := ApplyRows(p, rows, grid); got != 3 {
		t.Errorf("%d usable rows, want 3", got)
	}
	if notAList, err := rowsOf([]byte(`{"not": "a list"}`)); err != nil || ApplyRows(p, notAList, nil) != 0 {
		t.Error("an answer that is not a list gave ships")
	}
	when, _ := ParseTime("2026-12-11T18:00:00+00:00")
	ships := map[string]picture.Blip{}
	for _, blip := range p.Snapshot(when + 5) {
		ships[blip.Name] = blip
	}
	fjord, nameless := ships["FJORD"], ships["MMSI 5"]
	if len(ships) != 2 || fjord.Category != "passenger" || *fjord.SpeedKmh != 18.5 || fjord.Status != "under way" || fjord.Source != Source {
		t.Errorf("ships: %+v", ships) // the military one is refused, as for the other feed
	}
	if nameless.SpeedKmh != nil || nameless.Category != "other" {
		t.Errorf("the nameless one: %+v", nameless)
	}
	if grid.Positions() != 2 {
		t.Errorf("the flow grid counted %d positions, want 2", grid.Positions())
	}
	for _, text := range []string{"2026-12-11T18:00:00Z", "2026-12-11T18:00:00", "2026-12-11T19:00:00.000+01:00"} {
		if got, ok := ParseTime(text); !ok || got != when {
			t.Errorf("%s: %v", text, got)
		}
	}
	if _, ok := ParseTime(5); ok {
		t.Error("a number was read as a time")
	}
}

// service is a stand-in for both BarentsWatch addresses.
type service struct {
	mu      sync.Mutex
	signIns int
	asked   []string // the "since" of each question; "-" when none
	answer  func(w http.ResponseWriter, signIn bool)
}

func (s *service) start(t *testing.T) *Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if r.URL.Path == "/token" {
			s.signIns++
			if err := r.ParseForm(); err != nil || r.PostForm.Get("scope") != "ais" || r.PostForm.Get("grant_type") != "client_credentials" ||
				r.PostForm.Get("client_id") != "me@example.com:test" || r.PostForm.Get("client_secret") != "made-up-secret" {
				t.Errorf("sign-in form: %v", r.PostForm)
			}
			s.answer(w, true)
			return
		}
		if r.Header.Get("Authorization") != "Bearer tok" || r.URL.Query().Get("modelType") != "Full" {
			t.Errorf("question: %s %s", r.Header.Get("Authorization"), r.URL.RawQuery)
		}
		since := "-"
		if r.URL.Query().Has("since") {
			since = r.URL.Query().Get("since")
		}
		s.asked = append(s.asked, since)
		s.answer(w, false)
	}))
	t.Cleanup(server.Close)
	return &Client{ID: "me@example.com:test", Secret: "made-up-secret", Clock: func() float64 { return 1000 },
		TokenURL: server.URL + "/token", LatestURL: server.URL + "/latest"}
}

func working(w http.ResponseWriter, signIn bool) {
	if signIn {
		fmt.Fprint(w, `{"access_token": "tok", "expires_in": 3600}`)
		return
	}
	fmt.Fprint(w, "["+row+"]")
}

func TestSignsInOnceThenAsksWithSince(t *testing.T) {
	s := &service{answer: working}
	client := s.start(t)
	zero := 0.0
	for _, since := range []*float64{nil, &zero} {
		if rows, err := client.Latest(context.Background(), since); err != nil || len(rows) != 1 {
			t.Fatalf("rows: %v %v", rows, err)
		}
	}
	if s.signIns != 1 || len(s.asked) != 2 || s.asked[0] != "-" || s.asked[1] != "1970-01-01T00:00:00Z" {
		t.Errorf("%d sign-ins, asked %v", s.signIns, s.asked)
	}
	now := 1000.0
	client.Clock = func() float64 { return now }
	now = 1000 + 3600 - 60 // the token is about to run out
	if _, err := client.Latest(context.Background(), nil); err != nil || s.signIns != 2 {
		t.Errorf("a token about to run out was used again: %d sign-ins, %v", s.signIns, err)
	}
}

func TestRefusedCredentialsAndOutagesAreToldApart(t *testing.T) {
	refusing := (&service{answer: func(w http.ResponseWriter, signIn bool) { http.Error(w, `{"error": "invalid_client"}`, 400) }}).start(t)
	_, err := refusing.Latest(context.Background(), nil)
	if !errors.Is(err, ErrRefused) || strings.Contains(err.Error(), "made-up-secret") {
		t.Errorf("refused: %v", err)
	}
	failing := (&service{answer: func(w http.ResponseWriter, signIn bool) { http.Error(w, "down", 503) }}).start(t)
	if _, err := failing.Latest(context.Background(), nil); err == nil || errors.Is(err, ErrRefused) || err.Error() != "sign-in answered 503" {
		t.Errorf("an outage: %v", err)
	}
	gone := (&service{answer: working}).start(t)
	gone.TokenURL = "http://127.0.0.1:1/token?hint=made-up-secret" // nothing listens there
	if _, err := gone.Latest(context.Background(), nil); err == nil || errors.Is(err, ErrRefused) || strings.Contains(err.Error(), "made-up-secret") {
		t.Errorf("no answer at all: %v", err)
	}
	halfway := (&service{answer: func(w http.ResponseWriter, signIn bool) {
		if signIn {
			working(w, true)
			return
		}
		http.Error(w, "who are you", 401)
	}}).start(t)
	if _, err := halfway.Latest(context.Background(), nil); err == nil || halfway.token != "" {
		t.Errorf("a refused token was kept: %v", err)
	}
}

type counting struct {
	mu              sync.Mutex
	answered, total int
	idle            []time.Duration
	stopAfter       int
	stop            func()
}

func (c *counting) Wait(ctx context.Context, busy, idle time.Duration) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.idle = append(c.idle, idle)
	if len(c.idle) == c.stopAfter {
		c.stop()
	}
	return ctx.Err() == nil
}

func (c *counting) Asked(source string, answered bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.total++
	if answered {
		c.answered++
	}
}

func TestFollowStartsWhereItIsToldAndThenAsksSinceItsLastQuestion(t *testing.T) {
	s := &service{answer: working}
	client := s.start(t)
	ctx, stop := context.WithCancel(context.Background())
	keeper, p, kept := &counting{stopAfter: 2, stop: stop}, picture.New(false), 400.0
	Feed{Picture: p, Client: client, Keeper: keeper, Idle: 2 * time.Minute, Since: &kept, Logf: t.Logf}.Follow(ctx)
	if len(s.asked) != 2 || s.asked[0] != "1970-01-01T00:06:40Z" || s.asked[1] != "1970-01-01T00:16:30Z" { // 1000 s minus the overlap
		t.Errorf("asked: %v", s.asked)
	}
	if keeper.total != 2 || keeper.answered != 2 || keeper.idle[0] != 2*time.Minute {
		t.Errorf("counted %d of %d, idle %v", keeper.answered, keeper.total, keeper.idle)
	}
	when, _ := ParseTime("2026-12-11T18:00:00Z")
	if shown := p.Snapshot(when); len(shown) != 1 || shown[0].Name != "FJORD" {
		t.Errorf("picture: %+v", shown)
	}
}

func TestFollowStopsForGoodWhenTheCredentialsAreRefused(t *testing.T) {
	client := (&service{answer: func(w http.ResponseWriter, signIn bool) { http.Error(w, "no", 401) }}).start(t)
	keeper, said := &counting{}, []string{}
	Feed{Picture: picture.New(false), Client: client, Keeper: keeper,
		Logf: func(format string, args ...any) { said = append(said, fmt.Sprintf(format, args...)) }}.Follow(context.Background())
	if keeper.total != 1 || keeper.answered != 0 || len(said) != 1 || !strings.HasPrefix(said[0], "Norwegian ship feed stopped: sign-in refused") {
		t.Errorf("counted %d, said %v", keeper.total, said)
	}
}

func TestFollowSlowsDownWhenTheServiceIsDown(t *testing.T) {
	client := (&service{answer: func(w http.ResponseWriter, signIn bool) { http.Error(w, "down", 503) }}).start(t)
	ctx, stop := context.WithCancel(context.Background())
	keeper, said := &counting{}, ""
	Feed{Picture: picture.New(false), Client: client, Keeper: keeper, Logf: func(format string, args ...any) {
		said = fmt.Sprintf(format, args...)
		stop()
	}}.Follow(ctx)
	if keeper.total != 1 || said != "Norwegian ship feed: sign-in answered 503; trying again in 60 s" {
		t.Errorf("counted %d, said %q", keeper.total, said)
	}
}

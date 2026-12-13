// Package web is the page and the API it asks (docs/GO_PLAN.md). The addresses and the answers are
// the Python version's: the page is carried over unchanged.
package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"slices"
	"strings"

	"github.com/Tdude/blipwatch/internal/destinations"
	"github.com/Tdude/blipwatch/internal/encounters"
	"github.com/Tdude/blipwatch/internal/flow"
	"github.com/Tdude/blipwatch/internal/identity"
	"github.com/Tdude/blipwatch/internal/picture"
	"github.com/Tdude/blipwatch/internal/reader"
	"github.com/Tdude/blipwatch/internal/region"
	"github.com/Tdude/blipwatch/internal/rules"
	"github.com/Tdude/blipwatch/internal/weather"
)

const (
	revalidate   = "no-cache"      // the page and its scripts: always checked with the server before use
	keepForADay  = "max-age=86400" // the coastline
	indexName    = "index.html"
	staticPrefix = "/static/"
)

// Config is everything the server is given. Nothing here is read from the environment.
type Config struct {
	Static             fs.FS          // the page's files
	Coastline          []byte         // answered at /api/coastline
	Region             region.Region  // where the map starts
	Sources            []string       // the credit line of every feed that is on
	FrameAncestors     string         // BLIPWATCH_FRAME_ANCESTORS
	HeadTags           string         // link-preview tags from ShareTags, or ""
	Clock              func() float64 // seconds since 1970
	Picture            *picture.Picture
	Rules              RuleStore
	Accounts           *identity.Accounts
	Flow               *flow.Grid                     // where ships travel and wait; nil starts an empty one
	Tracker            *encounters.Tracker            // nil: no encounters are tracked
	Events             EventStore                     // nil: ended encounters are not kept
	Reader             *reader.Reader                 // nil: the AI reader is switched off
	CoastKm            func(lat, lon float64) float64 // km to the coast, for the reader's facts; may be nil
	Weather            *weather.Weather               // nil: paddling weather is switched off
	WeatherMembersOnly bool                           // the weather is only for people who are signed in
	// BlipsEvery is how many seconds one built map answer serves everyone with the same rules: the
	// answer is then at most that old. 0 builds it for every request.
	BlipsEvery float64
	// Visit is called when somebody asks for the map, so the feeds know they are watched. May be nil.
	Visit func()
	// Heard says when a feed was last heard from. A ship is silent only as far as its feed has
	// spoken since: one we did not ask about is not one that went quiet. May be nil.
	Heard func(source string) (when float64, known bool)
	// RequireAccounts: with no account yet, nobody may change anything (instead of everybody). For an
	// installation others can reach, where "open until the first account" would be an open door.
	RequireAccounts bool
	Cookie          CookieRules
	Proxies         Proxies // whose word about the visitor's address is believed
}

// RuleStore keeps the rules in force. rules.Store is the one that exists.
type RuleStore interface {
	Get() rules.Set
	Replace(rules.Set) error
}

type server struct {
	config    Config
	policy    string
	files     map[string]asset
	index     asset
	coastline asset
	tries     *identity.Throttle // wrong passwords and wrong invites
	slips     *identity.Throttle // refused names and passwords when joining
	built     builtBlips
	lookups   *identity.Throttle // weather for places picked on the map
	readings  *identity.Throttle // questions to the AI reader
}

// New builds the handler. It fails when the page's files cannot be read or a setting is missing.
func New(config Config) (http.Handler, error) {
	if config.Static == nil || config.Clock == nil || config.Picture == nil || config.Rules == nil || config.Accounts == nil {
		return nil, errors.New("web: the page's files, a clock, a picture, the rules and the accounts are needed")
	}
	if config.Flow == nil {
		config.Flow = flow.New()
	}
	if config.Cookie.Path == "" {
		config.Cookie.Path = "/"
	}
	files, err := loadAssets(config.Static)
	if err != nil {
		return nil, err
	}
	page, found := files[indexName]
	if !found {
		return nil, errors.New("web: the page's files hold no index.html")
	}
	if config.HeadTags != "" {
		with := bytes.Replace(page.body, []byte("</head>"), []byte(config.HeadTags+"</head>"), 1)
		if page, err = newAsset(indexName, with); err != nil {
			return nil, err
		}
	}
	coastline, err := newAsset("coastline.json", config.Coastline)
	if err != nil {
		return nil, err
	}
	policy, refused := ContentPolicy(config.FrameAncestors)
	if refused > 0 {
		log.Printf("BLIPWATCH_FRAME_ANCESTORS: ignored %d value(s) that are not an origin", refused)
	}
	s := &server{config: config, policy: policy, files: files, index: page, coastline: coastline,
		tries: identity.NewThrottle(loginTries, loginWindow), slips: identity.NewThrottle(joinSlips, loginWindow)}
	s.built.every, s.lookups = config.BlipsEvery, identity.NewThrottle(lookupsPerMinute, lookupWindow)
	s.readings = identity.NewThrottle(readingsPerMinute, readingsWindow)
	return s.safeHeaders(s.routes()), nil
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) { s.index.serve(w, r, revalidate) })
	mux.HandleFunc("GET "+staticPrefix, s.static)
	mux.HandleFunc("GET /api/coastline", func(w http.ResponseWriter, r *http.Request) {
		s.coastline.serve(w, r, keepForADay)
	})
	mux.HandleFunc("GET /api/about", s.about)
	mux.HandleFunc("GET /api/rules", s.rules)
	mux.HandleFunc("PUT /api/rules", s.putRules)
	mux.HandleFunc("GET /api/blips", s.blips)
	mux.HandleFunc("GET /api/encounters", s.encounters)
	mux.HandleFunc("GET /api/destinations", s.destinations)
	mux.HandleFunc("GET /api/flow", s.flow)
	mux.HandleFunc("POST /api/explain", s.explain)
	mux.HandleFunc("GET /api/paddling", s.paddling)
	mux.HandleFunc("GET /api/paddling/point", s.paddlingPoint)
	s.accountRoutes(mux)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { fail(w, http.StatusNotFound, "Not Found") })
	return mux
}

// safeHeaders adds to every answer, errors included: what the page may load, and "do not guess types".
func (s *server) safeHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", s.policy)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		next.ServeHTTP(w, r)
	})
}

func (s *server) static(w http.ResponseWriter, r *http.Request) {
	file, found := s.files[strings.TrimPrefix(r.URL.Path, staticPrefix)]
	if !found {
		fail(w, http.StatusNotFound, "Not Found")
		return
	}
	file.serve(w, r, revalidate)
}

type aboutRegion struct {
	Name string  `json:"name"`
	Lon  float64 `json:"lon"`
	Lat  float64 `json:"lat"`
	Span float64 `json:"span"`
}

type aboutAnswer struct {
	Attribution  string      `json:"attribution"`
	ShowMilitary bool        `json:"show_military"`
	Reader       *string     `json:"reader"`
	Paddling     bool        `json:"paddling"`
	Region       aboutRegion `json:"region"`
}

func (s *server) about(w http.ResponseWriter, r *http.Request) {
	found, ok := s.who(w, r)
	if !ok {
		return
	}
	home, sources := s.config.Region, s.config.Sources
	if s.seesWeather(found) {
		sources = append(slices.Clone(sources), weather.Attribution)
	}
	answer(w, r, aboutAnswer{
		Attribution:  strings.Join(sources, " · "),
		ShowMilitary: s.config.Picture.ShowMilitary() && found.seesMilitary(),
		Paddling:     s.seesWeather(found),
		Reader:       s.config.Reader.Model(),
		Region:       aboutRegion{Name: home.Name, Lon: home.HomeLon, Lat: home.HomeLat, Span: home.HomeSpan},
	})
}

type rulesAnswer struct {
	Rules      []rules.Rule `json:"rules"`
	Domains    []string     `json:"domains"`
	Categories []string     `json:"categories"`
}

func (s *server) rules(w http.ResponseWriter, r *http.Request) {
	found, ok := s.who(w, r)
	if !ok {
		return
	}
	current, err := s.rulesOf(found)
	if err != nil {
		broken(w, err)
		return
	}
	answer(w, r, rulesAnswer{Rules: current.Rules, Domains: picture.Domains(), Categories: picture.Categories()})
}

// putRules saves a set of rules: the one shared set while no accounts exist, as on a fresh clone;
// otherwise the signed-in person's own.
func (s *server) putRules(w http.ResponseWriter, r *http.Request) {
	found, ok := s.who(w, r)
	if !ok {
		return
	}
	if !found.canEdit() {
		fail(w, http.StatusUnauthorized, signInFirst)
		return
	}
	text, read := readBody(w, r)
	if !read {
		return
	}
	set, err := rules.Parse(text)
	if err != nil {
		fail(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if found.openMode {
		err = s.config.Rules.Replace(set)
	} else {
		err = s.config.Accounts.Save(found.user.ID, "rules", set)
	}
	if err != nil {
		log.Printf("web: %v", err)
		fail(w, http.StatusInternalServerError, "The rules could not be saved.")
		return
	}
	answer(w, r, map[string][]rules.Rule{"rules": set.Rules})
}

// blipRow is a blip as the page is told about it: with the ids of the rules it matches, and the
// country its destination text names (nil when none can be read).
type blipRow struct {
	picture.Blip
	Flags    []string `json:"flags"`
	BoundFor *string  `json:"bound_for"`
}

type blipsAnswer struct {
	Time  float64   `json:"time"`
	Blips []blipRow `json:"blips"`
}

func (s *server) blips(w http.ResponseWriter, r *http.Request) {
	found, ok := s.who(w, r)
	if !ok {
		return
	}
	if s.config.Visit != nil {
		s.config.Visit()
	}
	current, err := s.rulesOf(found)
	if err != nil {
		broken(w, err)
		return
	}
	made, err := s.built.get(s.config.Clock(), current, found.seesMilitary(), func(now float64) (asset, error) {
		return s.buildBlips(now, current, found)
	})
	if err != nil {
		broken(w, err)
		return
	}
	made.serve(w, r, revalidate)
}

// asOf is the moment a blip's silence is judged at: now, or when its feed was last heard from.
func (s *server) asOf(blip picture.Blip, now float64) float64 {
	if s.config.Heard == nil {
		return now
	}
	if heard, known := s.config.Heard(blip.Source); known && heard < now {
		return heard
	}
	return now
}

func (s *server) buildBlips(now float64, current rules.Set, found viewer) (asset, error) {
	together := s.together()
	shown := found.visible(s.config.Picture.Snapshot(now))
	rows := make([]blipRow, 0, len(shown))
	for _, blip := range shown {
		rows = append(rows, blipRow{Blip: blip, Flags: current.Flags(blip, s.asOf(blip, now), together),
			BoundFor: destinations.BoundFor(blip.Destination)})
	}
	text, err := json.Marshal(blipsAnswer{Time: now, Blips: rows})
	if err != nil {
		return asset{}, err
	}
	return newAnswer(text)
}

// answer writes a JSON answer, compressed when it is large and the browser takes that.
func answer(w http.ResponseWriter, r *http.Request, body any) {
	text, err := json.Marshal(body)
	if err != nil {
		log.Printf("web: could not write an answer: %v", err)
		fail(w, http.StatusInternalServerError, "Internal Server Error")
		return
	}
	if len(text) >= gzipFrom && acceptsGzip(r) {
		if packed, err := compress(text); err == nil {
			w.Header().Set("Content-Encoding", "gzip")
			text = packed
		}
	}
	w.Header().Set("Vary", "Accept-Encoding")
	send(w, http.StatusOK, text)
}

// fail answers an error the way the page expects it: {"detail": "..."}.
func fail(w http.ResponseWriter, status int, detail string) {
	text, err := json.Marshal(map[string]string{"detail": detail})
	if err != nil {
		status, text = http.StatusInternalServerError, []byte(`{"detail":"Internal Server Error"}`)
	}
	send(w, status, text)
}

func send(w http.ResponseWriter, status int, text []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", fmt.Sprint(len(text)))
	w.WriteHeader(status)
	if _, err := w.Write(text); err != nil {
		return // the browser went away
	}
}

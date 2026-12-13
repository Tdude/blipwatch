package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"mime"
	"net/http"
	"regexp"
	"slices"
	"unicode/utf8"
)

const largestBody = 256 << 10 // bytes: fifty rules are a few kilobytes, everything else is smaller

// readJSON reads a request's body into into, refusing anything that is not exactly what is asked
// for. It answers the refusal itself and returns false. JSON only: a form on another site cannot
// send that without asking the browser's permission first, which this app never gives.
func readJSON(w http.ResponseWriter, r *http.Request, into any) bool {
	text, ok := readBody(w, r)
	if !ok {
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(text))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		fail(w, http.StatusUnprocessableEntity, "That could not be read. Check the values.")
		return false
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		fail(w, http.StatusUnprocessableEntity, "That could not be read. Check the values.")
		return false
	}
	return true
}

func jsonOnly(w http.ResponseWriter, r *http.Request) bool {
	if kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || kind != "application/json" {
		fail(w, http.StatusUnsupportedMediaType, "Send this as application/json.")
		return false
	}
	return true
}

func readBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	if !jsonOnly(w, r) {
		return nil, false
	}
	text, err := io.ReadAll(http.MaxBytesReader(w, r.Body, largestBody))
	if err != nil {
		fail(w, http.StatusRequestEntityTooLarge, "That is too much to send here.")
		return nil, false
	}
	return text, true
}

func between(text *string, least, most int) bool {
	if text == nil {
		return false
	}
	n := utf8.RuneCountInString(*text)
	return n >= least && n <= most
}

type loginBody struct {
	Name     *string `json:"name"`
	Password *string `json:"password"`
}

func (b loginBody) ok() bool { return between(b.Name, 1, 64) && between(b.Password, 1, 200) }

var inviteShape = regexp.MustCompile(`^[A-Za-z0-9_-]{20,100}$`)

type joinBody struct {
	Invite   *string `json:"invite"`
	Name     *string `json:"name"`
	Password *string `json:"password"`
}

func (b joinBody) ok() bool {
	return b.Invite != nil && inviteShape.MatchString(*b.Invite) && between(b.Name, 1, 64) && between(b.Password, 1, 200)
}

type switchBody struct {
	On *bool `json:"on"`
}

// layers is which layers of the map a person has switched on.
type layers struct {
	Ships     bool   `json:"ships"`
	Planes    bool   `json:"planes"`
	Flow      bool   `json:"flow"`
	Waiting   bool   `json:"waiting"`
	FlowGroup string `json:"flow_group"`
}

func defaultLayers() layers {
	return layers{Ships: true, Planes: true, Flow: true, Waiting: true, FlowGroup: "all"}
}

var flowGroups = []string{"all", "cargo", "tanker", "passenger", "other"}

// parseLayers reads layers as sent or saved: what is missing keeps its default, anything unknown is refused.
func parseLayers(text []byte) (layers, bool) {
	var wire struct {
		Ships, Planes, Flow, Waiting *bool
		FlowGroup                    *string `json:"flow_group"`
	}
	decoder := json.NewDecoder(bytes.NewReader(text))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&wire); err != nil {
		return layers{}, false
	}
	result := defaultLayers()
	for _, field := range []struct {
		sent *bool
		into *bool
	}{{wire.Ships, &result.Ships}, {wire.Planes, &result.Planes}, {wire.Flow, &result.Flow}, {wire.Waiting, &result.Waiting}} {
		if field.sent != nil {
			*field.into = *field.sent
		}
	}
	if wire.FlowGroup != nil {
		if !slices.Contains(flowGroups, *wire.FlowGroup) {
			return layers{}, false
		}
		result.FlowGroup = *wire.FlowGroup
	}
	return result, true
}

// tails is how the moving tails of the flow view are drawn. Sliders are 0–1; the page turns them into pixels.
type tails struct {
	ByClass   bool    `json:"by_class"`
	Cargo     string  `json:"cargo"`
	Tanker    string  `json:"tanker"`
	Passenger string  `json:"passenger"`
	Other     string  `json:"other"`
	Length    float64 `json:"length"`
	Speed     float64 `json:"speed"`
	Opacity   float64 `json:"opacity"`
	Width     float64 `json:"width"`
	Amount    int     `json:"amount"`
}

func defaultTails() tails {
	return tails{ByClass: true, Cargo: "#141216", Tanker: "#ee2a7b", Passenger: "#1f6f8f", Other: "#8a6a00",
		Length: 0.7, Speed: 1.0, Opacity: 0.8, Width: 1.3, Amount: 1600}
}

var colour = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// parseTails reads tail settings as sent or saved, each value within its range.
func parseTails(text []byte) (tails, bool) {
	var wire struct {
		ByClass                               *bool `json:"by_class"`
		Cargo, Tanker, Passenger, Other       *string
		Length, Speed, Opacity, Width, Amount *float64
	}
	decoder := json.NewDecoder(bytes.NewReader(text))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&wire); err != nil {
		return tails{}, false
	}
	result := defaultTails()
	if wire.ByClass != nil {
		result.ByClass = *wire.ByClass
	}
	for _, field := range []struct {
		sent *string
		into *string
	}{{wire.Cargo, &result.Cargo}, {wire.Tanker, &result.Tanker}, {wire.Passenger, &result.Passenger}, {wire.Other, &result.Other}} {
		if field.sent == nil {
			continue
		}
		if !colour.MatchString(*field.sent) {
			return tails{}, false
		}
		*field.into = *field.sent
	}
	for _, field := range []struct {
		sent        *float64
		into        *float64
		least, most float64
	}{{wire.Length, &result.Length, 0, 1}, {wire.Speed, &result.Speed, 0, 1}, {wire.Opacity, &result.Opacity, 0.1, 1}, {wire.Width, &result.Width, 0.5, 4}} {
		if field.sent == nil {
			continue
		}
		if *field.sent < field.least || *field.sent > field.most {
			return tails{}, false
		}
		*field.into = *field.sent
	}
	if wire.Amount != nil {
		if *wire.Amount != math.Trunc(*wire.Amount) || *wire.Amount < 200 || *wire.Amount > 4000 {
			return tails{}, false
		}
		result.Amount = int(*wire.Amount)
	}
	return result, true
}

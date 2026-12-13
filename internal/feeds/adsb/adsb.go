// Package adsb reads aircraft from adsb.lol (community receivers, ODbL, no key today): the sky half
// of the picture.
//
// The feed answers per circle of at most 250 nautical miles, so a region is covered by a handful of
// circles, asked one at a time with a pause between them. Aircraft on the ground are left out,
// except helicopters. Aircraft the feed marks as military are dropped unless the admin switch is on
// (docs/DECISIONS.md D11, D15).
package adsb

import (
	"bytes"
	"encoding/json"
	"math"
	"strings"

	"github.com/Tdude/blipwatch/internal/picture"
)

const (
	// Attribution must be shown wherever this feed's data is shown.
	Attribution = "Aircraft: adsb.lol contributors, ODbL"
	// Source names this feed on a blip and to the keeper.
	Source = "aircraft"

	maxPositionAge = 60 // seconds: older positions are not worth showing
	knotKmh        = 1.852
	footM          = 0.3048
	militaryFlag   = 1
	helicopter     = "A7" // the feed's emitter category for rotorcraft
	surfacePrefix  = "C"  // surface vehicles and obstacles
	idLength       = 12
	textLength     = 60
	millis         = 1000
)

// ADS-B emitter category -> category.
var categories = map[string]string{"A1": "light aircraft", "A2": "light aircraft", "A3": "airliner", "A4": "airliner",
	"A5": "airliner", "A6": "fast jet", "A7": "helicopter", "B1": "glider", "B2": "balloon", "B4": "light aircraft",
	"B6": "drone"}

// text reads what the feed sends as a name: text as it is, a number as its digits, else nothing.
func text(value any) string {
	switch found := value.(type) {
	case string:
		return strings.TrimSpace(found)
	case json.Number:
		return found.String()
	}
	return ""
}

func category(emitter any, military bool) string {
	if military {
		return "military"
	}
	if code, isText := emitter.(string); isText {
		if named, known := categories[code]; known {
			return named
		}
	}
	return "aircraft"
}

// ParseAircraft turns one aircraft from the feed into a blip. It answers false for a landed
// aeroplane, a hidden, stale or malformed one. ac must be decoded with json.Number.
func ParseAircraft(ac any, now float64, showMilitary bool) (picture.Blip, bool) {
	fields, isObject := ac.(map[string]any)
	ident, hasID := fields["hex"].(string)
	lat, hasLat := picture.Number(fields["lat"])
	lon, hasLon := picture.Number(fields["lon"])
	if !isObject || !hasID || ident == "" || !hasLat || !hasLon || lat < -90 || lat > 90 || lon < -180 || lon > 180 {
		return picture.Blip{}, false
	}
	emitter, _ := fields["category"].(string)
	landed := fields["alt_baro"] == "ground"
	if (landed && emitter != helicopter) || strings.HasPrefix(emitter, surfacePrefix) {
		return picture.Blip{}, false // only a helicopter is kept when it has landed: it may be standing on a ship
	}
	age, _ := picture.Number(fields["seen_pos"])
	flags, hasFlags := picture.Whole(fields["dbFlags"])
	military := hasFlags && flags&militaryFlag != 0
	if age > maxPositionAge || (military && !showMilitary) {
		return picture.Blip{}, false
	}
	callsign, registration, model := text(fields["flight"]), text(fields["r"]), text(fields["t"])
	blip := picture.Blip{ID: "plane:" + picture.Cut(strings.ToLower(strings.TrimSpace(ident)), idLength), Domain: "plane",
		Name: named(callsign, registration, ident), Category: category(fields["category"], military), Lat: lat, Lon: lon,
		Time: now - age, Note: note(model, registration, callsign), Source: Source}
	if speed, known := picture.Number(fields["gs"]); known {
		kmh := picture.Rounded(speed*knotKmh, 1)
		blip.SpeedKmh = &kmh
	}
	if course, known := picture.Number(fields["track"]); known && course >= 0 && course < 360 {
		blip.Course = &course
	}
	if feet, known := picture.Number(fields["alt_baro"]); known {
		metres := math.RoundToEven(feet * footM)
		blip.AltitudeM = &metres
	}
	if landed {
		ground := 0.0
		blip.AltitudeM, blip.Status = &ground, "landed"
	}
	return blip, true
}

func named(callsign, registration, ident string) string {
	for _, name := range []string{callsign, registration} {
		if name != "" {
			return picture.Cut(name, textLength)
		}
	}
	return picture.Cut(strings.ToUpper(ident), textLength)
}

// note is the aircraft type, and the registration when the name is the call sign.
func note(model, registration, callsign string) string {
	parts := []string{}
	if model != "" {
		parts = append(parts, model)
	}
	if callsign != "" && registration != "" {
		parts = append(parts, registration)
	}
	return picture.Cut(strings.Join(parts, " · "), textLength)
}

// ParseResponse reads one answer of the feed: {"now": milliseconds, "ac": [...]}. now is used when
// the answer carries no clock of its own. An answer that is not what the feed promises gives nothing.
func ParseResponse(body []byte, now float64, showMilitary bool) []picture.Blip {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var answer map[string]any
	if err := decoder.Decode(&answer); err != nil {
		return nil
	}
	aircraft, isList := answer["ac"].([]any)
	if !isList {
		return nil
	}
	if stamp, known := picture.Number(answer["now"]); known && stamp != 0 {
		now = stamp / millis
	}
	blips := make([]picture.Blip, 0, len(aircraft))
	for _, ac := range aircraft {
		if blip, usable := ParseAircraft(ac, now, showMilitary); usable {
			blips = append(blips, blip)
		}
	}
	return blips
}

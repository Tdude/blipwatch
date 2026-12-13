// Package barents reads Norwegian ships from BarentsWatch: an optional second ship feed, used only
// when credentials are set.
//
// BarentsWatch is the Norwegian authorities' open data service. Its live ship positions are free
// but need a self-registered API client (README, "Norwegian ships"). The app asks for "the latest
// position of every ship that has reported since my last question": one request at a time, as
// their guidelines ask. Licence NLOD; credit "Data delivered by BarentsWatch" (docs/DECISIONS.md D22).
package barents

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/Tdude/blipwatch/internal/picture"
)

const (
	// Attribution must be shown wherever this feed's data is shown.
	Attribution = "Data delivered by BarentsWatch (barentswatch.no), NLOD"
	// Source names this feed on a blip and to the keeper.
	Source = "Norwegian ships"
	// The settings that hold the credentials.
	IDVariable, SecretVariable = "BARENTSWATCH_CLIENT_ID", "BARENTSWATCH_CLIENT_SECRET"

	withoutZone = "2006-01-02T15:04:05.999999999" // a time written without a zone is UTC
	millis      = 1000
)

// Sink is told about every position of a ship whose kind is known: the flow grid.
type Sink interface {
	Add(blipID, category string, position picture.Position)
}

// ParseTime reads the feed's ISO time as seconds since 1970.
func ParseTime(value any) (float64, bool) {
	text, isText := value.(string)
	if !isText {
		return 0, false
	}
	when, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		if when, err = time.Parse(withoutZone, text); err != nil {
			return 0, false
		}
	}
	return float64(when.UnixMicro()) / (millis * millis), true
}

// Ship is one row of the "combined" answer.
type Ship struct {
	MMSI        int64
	Name        string
	Type        *int
	Position    picture.Position
	Destination *string
}

// ParseRow reads one ship; false when the row cannot be used. row must be decoded with json.Number.
func ParseRow(row any) (Ship, bool) {
	fields, isObject := row.(map[string]any)
	mmsi, hasNumber := picture.Whole(fields["mmsi"])
	when, hasTime := ParseTime(fields["msgtime"])
	if !isObject || !hasNumber || !hasTime {
		return Ship{}, false
	}
	position, usable := picture.ShipPosition(map[string]any{"lat": fields["latitude"], "lon": fields["longitude"],
		"time": json.Number(strconv.FormatFloat(when, 'f', -1, 64)), "sog": fields["speedOverGround"],
		"cog": fields["courseOverGround"], "navStat": fields["navigationalStatus"]})
	if !usable {
		return Ship{}, false
	}
	position.Source = Source
	ship := Ship{MMSI: int64(mmsi), Position: position}
	ship.Name, _ = fields["name"].(string)
	if kind, whole := picture.Whole(fields["shipType"]); whole {
		ship.Type = &kind
	}
	if wanted, isText := fields["destination"].(string); isText {
		ship.Destination = &wanted
	}
	return ship, true
}

// rowsOf decodes an answer: a list of rows, numbers kept as written.
func rowsOf(body []byte) ([]any, error) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var answer any
	if err := decoder.Decode(&answer); err != nil {
		return nil, err
	}
	rows, _ := answer.([]any) // anything but a list is an answer with no ships
	return rows, nil
}

// ApplyRows puts the ships of one answer into the picture (and the sink, when one is given), and
// returns how many were usable. Military vessels are refused by the picture, as for the other feed.
func ApplyRows(p *picture.Picture, rows []any, sink Sink) int {
	count := 0
	for _, row := range rows {
		ship, usable := ParseRow(row)
		if !usable {
			continue
		}
		p.SetShipInfo(ship.MMSI, ship.Name, ship.Type, ship.Destination)
		p.SetShipPosition(ship.MMSI, ship.Position)
		if category, known := p.CategoryOfShip(ship.MMSI); known && sink != nil {
			sink.Add(fmt.Sprintf("ship:%d", ship.MMSI), category, ship.Position)
		}
		count++
	}
	return count
}

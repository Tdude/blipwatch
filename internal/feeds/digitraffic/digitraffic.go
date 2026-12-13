// Package digitraffic is the Finnish ship feed (Fintraffic, CC BY 4.0): one REST call for an instant
// start, then the MQTT stream. Checked live 2026-12-11 (docs/DECISIONS.md D2): topics are
// vessels-v2/<mmsi>/location, vessels-v2/<mmsi>/metadata and vessels-v2/status (a heartbeat).
package digitraffic

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/Tdude/blipwatch/internal/picture"
)

const (
	// Attribution must be shown on every page that shows this feed's data (docs/PLAN.md section 2).
	Attribution = "Source: Fintraffic / digitraffic.fi, license CC 4.0 BY"
	// DefaultUser is sent in the Digitraffic-User header the service asks for (no personal data).
	DefaultUser = "ais-recorder/0.1"

	host         = "meri.digitraffic.fi"
	root         = "vessels-v2"
	subscription = root + "/#"

	// Source names this feed on a blip and to the keeper.
	Source = "Finnish ships"

	// Kinds of message.
	Location = "location"
	Metadata = "metadata"
	Status   = "status"
)

// ParseTopic reads "vessels-v2/230151360/location" as (230151360, "location"). The status topic has
// no vessel: hasVessel is false. ok is false for any other topic.
func ParseTopic(topic string) (mmsi int64, kind string, hasVessel, ok bool) {
	parts := strings.Split(topic, "/")
	if parts[0] != root {
		return 0, "", false, false
	}
	if len(parts) == 2 && parts[1] == Status {
		return 0, Status, false, true
	}
	if len(parts) != 3 || (parts[2] != Location && parts[2] != Metadata) || !allDigits(parts[1]) {
		return 0, "", false, false
	}
	mmsi, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return 0, "", false, false
	}
	return mmsi, parts[2], true, true
}

func allDigits(text string) bool {
	if text == "" {
		return false
	}
	for _, c := range text {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// object decodes a JSON object, keeping numbers as written so whole numbers can be told from fractions.
func object(payload []byte) (map[string]any, bool) {
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, false
	}
	data, isObject := value.(map[string]any)
	return data, isObject
}

// nameOf reads a name the way the Python version does: text as it is, a number as its digits, else none.
func nameOf(value any) string {
	switch name := value.(type) {
	case string:
		return name
	case json.Number:
		return name.String()
	}
	return ""
}

func textOf(value any) *string {
	if text, isText := value.(string); isText {
		return &text
	}
	return nil
}

func typeOf(value any) *int {
	if shipType, whole := picture.Whole(value); whole {
		return &shipType
	}
	return nil
}

// Sink is told about every position of a ship whose kind is known: the flow grid.
type Sink interface {
	Add(blipID, category string, position picture.Position)
}

// Apply puts one stream message into the picture, and its position into the sink when one is given.
// Topics and payloads that are not what the feed promises are ignored: a bad message must never
// stop the map.
func Apply(p *picture.Picture, topic string, payload []byte, sink Sink) {
	mmsi, kind, hasVessel, ok := ParseTopic(topic)
	if !ok || !hasVessel {
		return
	}
	data, isObject := object(payload)
	if !isObject {
		return
	}
	ApplyData(p, mmsi, kind, data, sink)
}

// ApplyData is Apply for a message already taken apart, as a recording holds it: the vessel, the
// kind (Metadata or Location) and the payload decoded with json.Number.
func ApplyData(p *picture.Picture, mmsi int64, kind string, data map[string]any, sink Sink) {
	switch kind {
	case Metadata:
		p.SetShipInfo(mmsi, nameOf(data["name"]), typeOf(data["type"]), textOf(data["destination"]))
	case Location:
		position, usable := picture.ShipPosition(data)
		if !usable {
			return
		}
		position.Source = Source
		p.SetShipPosition(mmsi, position)
		if category, known := p.CategoryOfShip(mmsi); known && sink != nil {
			sink.Add(fmt.Sprintf("ship:%d", mmsi), category, position)
		}
	}
}

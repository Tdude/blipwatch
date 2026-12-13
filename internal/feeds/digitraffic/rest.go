package digitraffic

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/Tdude/blipwatch/internal/picture"
)

const (
	restBase     = "https://" + host + "/api/ais/v1"
	largestReply = 64 << 20 // bytes: the two answers are a few megabytes; more than this is not them
)

func mmsiOf(value any) (int64, bool) {
	number, isNumber := value.(json.Number)
	if !isNumber {
		return 0, false
	}
	mmsi, err := number.Int64()
	return mmsi, err == nil
}

// ApplyVessels puts REST /vessels rows (names and types) into the picture. It returns how many were usable.
func ApplyVessels(p *picture.Picture, vessels []any) int {
	usable := 0
	for _, row := range vessels {
		vessel, isObject := row.(map[string]any)
		if !isObject {
			continue
		}
		mmsi, ok := mmsiOf(vessel["mmsi"])
		if !ok {
			continue
		}
		p.SetShipInfo(mmsi, nameOf(vessel["name"]), typeOf(vessel["shipType"]), textOf(vessel["destination"]))
		usable++
	}
	return usable
}

// locationOf reads one GeoJSON feature of REST /locations as a vessel and an AIS location payload.
func locationOf(feature any) (int64, map[string]any, bool) {
	fields, isObject := feature.(map[string]any)
	if !isObject {
		return 0, nil, false
	}
	mmsi, hasVessel := mmsiOf(fields["mmsi"])
	geometry, _ := fields["geometry"].(map[string]any)
	coordinates, _ := geometry["coordinates"].([]any)
	properties, hasProperties := fields["properties"].(map[string]any)
	if !hasVessel || len(coordinates) < 2 || !hasProperties {
		return 0, nil, false
	}
	stamp, isNumber := properties["timestampExternal"].(json.Number)
	if !isNumber {
		return 0, nil, false
	}
	millis, err := stamp.Float64()
	if err != nil {
		return 0, nil, false
	}
	seconds := json.Number(fmt.Sprint(millis / 1000))
	return mmsi, map[string]any{"lon": coordinates[0], "lat": coordinates[1], "sog": properties["sog"],
		"cog": properties["cog"], "navStat": properties["navStat"], "time": seconds}, true
}

// ApplyLocations puts a REST /locations GeoJSON collection (latest positions) into the picture.
// It returns how many were usable.
func ApplyLocations(p *picture.Picture, collection map[string]any) int {
	features, _ := collection["features"].([]any)
	usable := 0
	for _, feature := range features {
		mmsi, data, ok := locationOf(feature)
		if !ok {
			continue
		}
		if position, good := picture.ShipPosition(data); good {
			position.Source = Source
			p.SetShipPosition(mmsi, position)
			usable++
		}
	}
	return usable
}

func fetch(ctx context.Context, client *http.Client, address, user string, into any) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	request.Header.Set("Digitraffic-User", user) // gzip, which the service requires, is asked for by Go itself
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %s", address, response.Status)
	}
	decoder := json.NewDecoder(io.LimitReader(response.Body, largestReply))
	decoder.UseNumber()
	if err := decoder.Decode(into); err != nil {
		return fmt.Errorf("%s: %w", address, err)
	}
	return nil
}

// Seed loads names, types and latest positions over REST, so the map is full when the page opens
// and the military filter knows each vessel's type before it is shown.
func Seed(ctx context.Context, client *http.Client, p *picture.Picture, user string) (vessels, positions int, err error) {
	var rows []any
	if err := fetch(ctx, client, restBase+"/vessels", user, &rows); err != nil {
		return 0, 0, fmt.Errorf("could not load the starting picture: %w", err)
	}
	var collection map[string]any
	if err := fetch(ctx, client, restBase+"/locations", user, &collection); err != nil {
		return 0, 0, fmt.Errorf("could not load the starting picture: %w", err)
	}
	return ApplyVessels(p, rows), ApplyLocations(p, collection), nil
}

package picture

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
)

const (
	knotKmh            = 1.852
	speedNotAvailable  = 102.2 // knots: AIS sends 102.3 for "not available" and 102.2 for "that or more"
	courseNotAvailable = 360.0
	highestNavStatus   = 14
)

// Blip is anything that reports a position: a ship or an aircraft, as the page is told about it.
type Blip struct {
	ID          string   `json:"id"`     // "ship:230151360"
	Domain      string   `json:"domain"` // "ship" or "plane"
	Name        string   `json:"name"`
	Category    string   `json:"category"`
	Lat         float64  `json:"lat"`
	Lon         float64  `json:"lon"`
	SpeedKmh    *float64 `json:"speed"`
	Course      *float64 `json:"course"`
	Time        float64  `json:"time"` // seconds since 1970 of the last position
	AltitudeM   *float64 `json:"altitude"`
	Note        string   `json:"note"`        // for example aircraft type and registration
	Status      string   `json:"status"`      // ships: "moored", "anchored" or "under way", as the crew has set it
	Destination string   `json:"destination"` // ships: free text typed by the crew
	Source      string   `json:"-"`           // the feed that reported it; the page is not told
}

// Position is one report from a ship.
type Position struct {
	Lat      float64
	Lon      float64
	SpeedKmh *float64
	Course   *float64
	Time     float64
	Status   string
	Source   string // the feed that reported it
}

// AIS navigational status; everything else in range is some form of under way.
var navStatus = map[int]string{1: "anchored", 5: "moored"}

// Number reads a JSON number decoded with json.Number. Text, true, false and null are not numbers.
func Number(value any) (float64, bool) {
	text, isNumber := value.(json.Number)
	if !isNumber {
		return 0, false
	}
	parsed, err := text.Float64()
	return parsed, err == nil && !math.IsInf(parsed, 0) && !math.IsNaN(parsed)
}

// Whole reads a JSON number written without a fraction or an exponent, as feeds send ship types and
// status codes. 35 is whole; 35.0 is not, as in the Python version.
func Whole(value any) (int, bool) {
	text, isNumber := value.(json.Number)
	if !isNumber || strings.ContainsAny(text.String(), ".eE") {
		return 0, false
	}
	parsed, err := strconv.Atoi(text.String())
	return parsed, err == nil
}

// Rounded rounds the way the Python version does: to the nearest value with that many decimals of
// the exact number, so 0.25 becomes 0.2 and 2.675 becomes 2.67.
func Rounded(value float64, decimals int) float64 {
	rounded, err := strconv.ParseFloat(strconv.FormatFloat(value, 'f', decimals, 64), 64)
	if err != nil {
		return value // cannot happen for a finite number
	}
	return rounded
}

func oneDecimal(value float64) float64 { return Rounded(value, 1) }

var (
	pi       = math.Pi
	degToRad = pi / 180 // worked out in 64 bits while running, as Python does; Go's own constant can differ in the last bit
)

// Radians turns degrees into radians, giving the very number Python's math.radians gives.
func Radians(degrees float64) float64 { return degrees * degToRad }

// ShipPosition reads an AIS location payload (lat, lon, sog, cog, time, navStat), decoded with
// json.Number. It answers false when the payload cannot be used.
func ShipPosition(data map[string]any) (Position, bool) {
	lat, latOK := Number(data["lat"])
	lon, lonOK := Number(data["lon"])
	when, whenOK := Number(data["time"])
	if !latOK || !lonOK || !whenOK || lat < -90 || lat > 90 || lon < -180 || lon > 180 {
		return Position{}, false
	}
	position := Position{Lat: lat, Lon: lon, Time: when}
	if sog, ok := Number(data["sog"]); ok && sog >= 0 && sog < speedNotAvailable {
		speed := oneDecimal(sog * knotKmh)
		position.SpeedKmh = &speed
	}
	if cog, ok := Number(data["cog"]); ok && cog >= 0 && cog < courseNotAvailable {
		position.Course = &cog
	}
	if nav, ok := Whole(data["navStat"]); ok && nav >= 0 && nav <= highestNavStatus {
		position.Status = "under way"
		if named, known := navStatus[nav]; known {
			position.Status = named
		}
	}
	return position, true
}

// MilitaryShipType is the AIS type military vessels report.
const MilitaryShipType = 35

// AIS ship type -> category. The tens digit decides unless the exact type is listed.
var (
	exactType = map[int]string{30: "fishing", 31: "tug", 32: "tug", 33: "work boat", 34: "work boat",
		35: "military", 36: "sailing", 37: "pleasure", 50: "pilot", 51: "rescue", 52: "tug", 53: "work boat",
		54: "work boat", 55: "police", 58: "rescue"}
	tensType = map[int]string{4: "fast ferry", 6: "passenger", 7: "cargo", 8: "tanker"}
)

// ShipCategory names a ship from its AIS type; nil (unknown) and unlisted types are "other".
func ShipCategory(shipType *int) string {
	if shipType == nil {
		return "other"
	}
	if named, known := exactType[*shipType]; known {
		return named
	}
	if named, known := tensType[floorDiv(*shipType, 10)]; known {
		return named
	}
	return "other"
}

// floorDiv divides rounding down, as Python does for negative numbers too.
func floorDiv(a, b int) int {
	return int(math.Floor(float64(a) / float64(b)))
}

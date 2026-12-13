// Package destinations reads where a ship says it is going: the free text crews type as
// "destination", read as a country.
//
// The ship feeds stop at the edge of their receivers, but every ship states a destination, so traffic
// bound for Germany, Poland or Denmark can be counted and drawn as intentions even where it cannot be
// observed. The text is typed by hand: a port code ("DEHAM", "RU LED"), a name ("HAMBURG"), a route
// ("FI HEL>DE TRV"), or not a destination at all ("FOR ORDERS", "FAIRWAY WORKS"). It is read with
// plain rules; what they cannot read is counted as unclear, not guessed (docs/DECISIONS.md D23).
package destinations

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/Tdude/blipwatch/internal/picture"
)

// The kinds of reading.
const (
	Place   = "place"
	Working = "working" // not a destination
	Unclear = "unclear"
	None    = "none" // nothing typed
)

// Reading is what a destination text says. Country is a two-letter code, or "" when none could be read.
type Reading struct {
	Country string
	Kind    string
}

// Typed where a destination belongs, but describing work rather than a place.
var (
	working = regexp.MustCompile(`\b(ORDERS?|ASSISTANCE|TOWAGE|TUG|WORKS?|WORKING|RESEARCH|SURVEY|SAR|PATROL|DREDGING|` +
		`FISHING|FISH ?FARMS?|TESTPOINT|TRIALS?|ICEBREAKING|ESCORT|STANDBY|STAND BY|COASTGUARD|KYSTFART|` +
		`CH ?\d+|VHF ?\d*|TLF)\b`)
	routeSplit = regexp.MustCompile(`\s*(?:<->|<=>|<>|->|=>|>>|>|<| TO )\s*`)
	codeSpaced = regexp.MustCompile(`^([A-Z]{2})[ .]([A-Z]{3})\b`)
	codeJoined = regexp.MustCompile(`^([A-Z]{2})([A-Z]{3})$`)
	word       = regexp.MustCompile(`[A-Z][A-Z.\-]+`)
	tokenSplit = regexp.MustCompile(`[ \-]+`)
)

const (
	nothingTyped = " .-?0@" // a text of only these says nothing
	cacheSize    = 4096
)

// countryOf reads one end of a route: a known port name first, then a port code.
func countryOf(part string) string {
	for _, name := range multiWord {
		if strings.Contains(part, name) {
			return portCountry[name]
		}
	}
	for _, found := range word.FindAllString(part, -1) {
		if code, known := portCountry[found]; known {
			return code
		}
	}
	if spaced := codeSpaced.FindStringSubmatch(part); spaced != nil {
		if _, known := countries[spaced[1]]; known {
			return spaced[1]
		}
	}
	for _, token := range tokenSplit.Split(part, -1) { // also FITKU-FILAN-SESTO
		if joined := codeJoined.FindStringSubmatch(token); joined != nil && slices.Contains(nearby, joined[1]) {
			return joined[1]
		}
	}
	return ""
}

func read(text string) Reading {
	cleaned := strings.Join(strings.Fields(strings.ReplaceAll(strings.ToUpper(text), "_", " ")), " ")
	if strings.Trim(cleaned, nothingTyped) == "" {
		return Reading{Kind: None}
	}
	parts := slices.DeleteFunc(routeSplit.Split(cleaned, -1), func(part string) bool { return part == "" })
	if hyphened := strings.Split(cleaned, "-"); len(parts) == 1 && len(hyphened) > 1 && codeJoined.MatchString(hyphened[len(hyphened)-1]) {
		parts = hyphened // codes joined by hyphens are a route too
	}
	for _, part := range slices.Backward(parts) { // a route names where it ends last
		if country := countryOf(part); country != "" {
			return Reading{Country: country, Kind: Place}
		}
	}
	if working.MatchString(cleaned) {
		return Reading{Kind: Working}
	}
	return Reading{Kind: Unclear}
}

// The same few hundred texts are asked about every few seconds, so readings are remembered.
var (
	mu         sync.Mutex
	remembered = map[string]Reading{}
)

// Read says what a destination text means.
func Read(text string) Reading {
	mu.Lock()
	defer mu.Unlock()
	if known, found := remembered[text]; found {
		return known
	}
	if len(remembered) >= cacheSize {
		clear(remembered)
	}
	reading := read(text)
	remembered[text] = reading
	return reading
}

// BoundFor is the country code a destination text names, or nil.
func BoundFor(text string) *string {
	if country := Read(text).Country; country != "" {
		return &country
	}
	return nil
}

// Row is one country in the summary, with the point its line is drawn to.
type Row struct {
	Country string  `json:"country"`
	Name    string  `json:"name"`
	Ships   int     `json:"ships"`
	Lon     float64 `json:"lon"`
	Lat     float64 `json:"lat"`
}

// Summary is ships per stated destination country, most first, and how many could not be read and why.
type Summary struct {
	Ships     int   `json:"ships"`
	Countries []Row `json:"countries"`
	Working   int   `json:"working"`
	Unclear   int   `json:"unclear"`
	None      int   `json:"none"`
}

// Summarise counts the ships among the blips.
func Summarise(blips []picture.Blip) Summary {
	summary, counts := Summary{Countries: []Row{}}, map[string]int{}
	for _, blip := range blips {
		if blip.Domain != "ship" {
			continue
		}
		summary.Ships++
		switch reading := Read(blip.Destination); reading.Kind {
		case Place:
			counts[reading.Country]++
		case Working:
			summary.Working++
		case Unclear:
			summary.Unclear++
		default:
			summary.None++
		}
	}
	for code, ships := range counts {
		at := countries[code]
		summary.Countries = append(summary.Countries, Row{Country: code, Name: at.name, Ships: ships, Lon: at.lon, Lat: at.lat})
	}
	slices.SortFunc(summary.Countries, func(a, b Row) int {
		return cmp.Or(cmp.Compare(b.Ships, a.Ships), cmp.Compare(a.Country, b.Country))
	})
	return summary
}

// CountryName is the name of a country code Read can give; "" for any other.
func CountryName(code string) string { return countries[code].name }

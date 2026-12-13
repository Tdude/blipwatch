package reader

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/Tdude/blipwatch/internal/coast"
	"github.com/Tdude/blipwatch/internal/destinations"
	"github.com/Tdude/blipwatch/internal/encounters"
	"github.com/Tdude/blipwatch/internal/flow"
	"github.com/Tdude/blipwatch/internal/picture"
	"github.com/Tdude/blipwatch/internal/rules"
)

const (
	knotKmh          = 1.852
	endedAfter       = 120 // seconds since an encounter was last seen: it is over
	thinHistoryHours = 0.5
	clockLayout      = "2006-01-02 15:04 UTC"
)

// Facts writes everything the model is told, as short sentences.
type Facts struct {
	CoastKm func(lat, lon float64) float64 // capped at coast.FarKm, as coast.Coast.Capped gives it
	Flow    *flow.Grid
}

func clock(when float64) string {
	return time.UnixMilli(int64(when * 1000)).UTC().Format(clockLayout)
}

func (f Facts) coast(lat, lon float64) string {
	if f.CoastKm == nil {
		return "distance to the coast not known"
	}
	if km := f.CoastKm(lat, lon); km < coast.FarKm {
		return fmt.Sprintf("about %.1f km from the coast", km)
	}
	return fmt.Sprintf("at least %.0f km from the mapped coast (or on land)", coast.FarKm)
}

func (f Facts) spot(lat, lon float64) string {
	here := flow.Busy{}
	if f.Flow != nil {
		here = f.Flow.Around(lat, lon)
	}
	if here.Hours < thinHistoryHours {
		return "Too little history to say how busy this spot usually is."
	}
	return fmt.Sprintf("Records of this spot cover only the last %.1f h: %d passages by moving ships and %d minutes of "+
		"ships lying still (all ships added together).", here.Hours, here.Passages, here.WaitingMinutes)
}

func duration(minutes float64) string {
	if minutes < 1 {
		return "less than a minute"
	}
	return fmt.Sprintf("%.0f minutes", minutes)
}

func describe(blip picture.Blip, now float64) string {
	parts := []string{fmt.Sprintf("%s: a %s (%s)", blip.Name, blip.Category, blip.Domain)}
	if blip.Note != "" {
		parts = append(parts, "type "+blip.Note)
	}
	if blip.Status != "" {
		parts = append(parts, "status set by the crew: "+blip.Status)
	}
	if blip.SpeedKmh != nil {
		parts = append(parts, fmt.Sprintf("reported speed %.0f km/h (%.0f knots)", *blip.SpeedKmh, *blip.SpeedKmh/knotKmh))
		if blip.Domain == "ship" && *blip.SpeedKmh > fastestShipKmh {
			parts = append(parts, fmt.Sprintf("which is not physically possible for a ship (the fastest ferries reach about "+
				"%.0f km/h, cargo ships and tankers about 45)", fastestShipKmh))
		}
	}
	if blip.AltitudeM != nil {
		parts = append(parts, fmt.Sprintf("altitude %.0f m", *blip.AltitudeM))
	}
	if blip.Destination != "" {
		typed := fmt.Sprintf("destination as typed by the crew: \"%s\"", blip.Destination)
		if country := destinations.BoundFor(blip.Destination); country != nil {
			typed += fmt.Sprintf(" (%s)", destinations.CountryName(*country))
		}
		parts = append(parts, typed)
	}
	parts = append(parts, fmt.Sprintf("last heard %.0f min ago", math.Max(0, math.RoundToEven((now-blip.Time)/60))))
	return strings.Join(parts, ", ") + "."
}

func value(rule rules.Rule) float64 {
	if rule.Value == nil {
		return 0
	}
	return *rule.Value
}

func ruleSentence(rule rules.Rule) string {
	what := "something the user set"
	switch rule.Kind {
	case rules.FasterThan:
		what = fmt.Sprintf("faster than %.6g km/h", value(rule))
	case rules.SilentFor:
		what = fmt.Sprintf("silent for more than %.6g minutes", value(rule))
	case rules.Inside:
		what = "inside an area the user drew"
	case rules.Outside:
		what = "outside an area the user drew"
	case rules.NameContains:
		text := ""
		if rule.Text != nil {
			text = *rule.Text
		}
		what = fmt.Sprintf("a name containing '%s'", text)
	case rules.MeetsAnother:
		what = fmt.Sprintf("close to another at sea for more than %.6g minutes", value(rule))
	}
	return fmt.Sprintf("It matched the user's rule: %s. The user's own label for that rule is a joke: \"%s\".", what, rule.Label)
}

// neighbours says whether the receivers still hear other ships where this one went silent.
func neighbours(blip picture.Blip, others []picture.Blip, now float64) string {
	heard, meaning := HeardNearby(blip, others, now), "which says little about coverage"
	if heard >= coveredBy {
		meaning = "so the receivers do cover this spot"
	} else if heard == 0 {
		meaning = "so coverage here may be thin"
	}
	return fmt.Sprintf("%d other ships within %.0f km were heard in the last %d minutes, %s.", heard, nearKm,
		heardRecentlySeconds/60, meaning)
}

// Blip is the facts about one blip and the rules it matched. others is every blip the asker may
// see: what the receivers hear around a silent ship is one of the facts.
func (f Facts) Blip(blip picture.Blip, matched []rules.Rule, now float64, others []picture.Blip) []string {
	facts := []string{fmt.Sprintf("Time now: %s.", clock(now)), describe(blip, now),
		fmt.Sprintf("Position %.3f N, %.3f E, %s.", blip.Lat, blip.Lon, f.coast(blip.Lat, blip.Lon))}
	for _, rule := range matched {
		facts = append(facts, ruleSentence(rule))
	}
	if len(matched) == 0 {
		facts = append(facts, "It matched no rule; the user is just curious.")
	}
	if blip.Domain == "ship" {
		if now-blip.Time >= silentEnoughSeconds {
			facts = append(facts, neighbours(blip, others, now))
		}
		facts = append(facts, f.spot(blip.Lat, blip.Lon))
	}
	return facts
}

func side(blip *picture.Blip, named encounters.Side, now float64) string {
	if blip != nil {
		return describe(*blip, now)
	}
	return fmt.Sprintf("%s: a %s (no longer on the map).", named.Name, named.Category)
}

// Encounter is the facts about one encounter. a and b are its blips when they are still on the map.
func (f Facts) Encounter(encounter encounters.Shown, a, b *picture.Blip, now float64) []string {
	together := " and are still together."
	if now-encounter.Last > endedAfter {
		together = fmt.Sprintf(", ending %s.", clock(encounter.Last))
	}
	guess := encounter.Likely
	if guess == "" {
		guess = "none"
	}
	return []string{
		fmt.Sprintf("Time now: %s.", clock(now)),
		fmt.Sprintf("Two blips stayed within %.0f m of each other for %s%s", encounters.CloseMeters, duration(encounter.Minutes), together),
		side(a, encounter.A, now), side(b, encounter.B, now),
		fmt.Sprintf("Closest distance %.0f m. Position %.3f N, %.3f E, %s.", encounter.ClosestM, encounter.Lat, encounter.Lon,
			f.coast(encounter.Lat, encounter.Lon)),
		fmt.Sprintf("Pairs nearer than %.0f km to the coast, moored ships, and two service boats together are never "+
			"listed, so this is not an ordinary quay.", encounters.OpenWaterKm),
		fmt.Sprintf("The app's own first guess from the two kinds: %s.", guess),
		f.spot(encounter.Lat, encounter.Lon),
	}
}

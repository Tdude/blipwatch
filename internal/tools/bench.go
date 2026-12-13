package tools

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"

	"github.com/Tdude/blipwatch/internal/encounters"
	"github.com/Tdude/blipwatch/internal/feeds/digitraffic"
	"github.com/Tdude/blipwatch/internal/flow"
	"github.com/Tdude/blipwatch/internal/picture"
	"github.com/Tdude/blipwatch/internal/reader"
	"github.com/Tdude/blipwatch/internal/recording"
	"github.com/Tdude/blipwatch/internal/rules"
)

// The benchmark gives numbers instead of impressions, from a recording. Part 1, alert volume: how
// many ships each speed and silence threshold would flag at the end of the recording, and what the
// crews say those ships are doing. Part 2 (bench_reader.go): cases with a known right verdict, read
// by a model. The right answers are the app designer's judgement, not truth from the sea (D18).

const (
	freshSeconds   = 300
	busyPassages   = 20
	openSeaKm      = 5.0
	metersPerDeg   = 111_200.0
	nearCoastKm    = 2.0
	slowestMoving  = 10.0
	fastestMoving  = 45.0
	granny         = "my granny"
	notStated      = "not stated"
	tooFastRule    = "too-fast"
	goneQuietRule  = "gone-quiet"
	secondsPerMin  = 60.0
	meetingSpeed   = 1.0
	firstHeardAgo  = 20.0
	secondHeardAgo = 10.0
)

var (
	speedThresholdsKmh   = []float64{45, 60, 80, 110}
	silenceThresholdsMin = []float64{15, 30, 60}
)

// Replay gives the picture and the flow grid as they stood at the end of a recording, and that moment.
func Replay(files []string, warn func(string, ...any)) (*picture.Picture, *flow.Grid, float64) {
	shown, grid, end := picture.New(false), flow.New(), 0.0
	apply := func(kind string) func(recording.Record) {
		return func(record recording.Record) {
			if mmsi, isVessel := recording.Integer(record.MMSI); record.Kind == kind && isVessel && record.Data != nil {
				digitraffic.ApplyData(shown, mmsi, kind, record.Data, grid)
				if when, isNumber := picture.Number(record.Data["time"]); kind == recording.Location && isNumber {
					end = max(end, when)
				}
			}
		}
	}
	// Names and types first, so every position can be placed.
	recording.ReadKinds(files, []string{recording.Metadata}, apply(recording.Metadata), func(string, ...any) {})
	recording.ReadKinds(files, []string{recording.Location}, apply(recording.Location), warn)
	return shown, grid, end
}

// VolumeRow is what one rule would flag.
type VolumeRow struct {
	Rule                                 string
	Flagged, Of                          int
	Moored, Anchored, UnderWay, Unstated int
}

func volumeRow(label string, ships []picture.Blip, flagged func(picture.Blip) bool) VolumeRow {
	row := VolumeRow{Rule: label, Of: len(ships)}
	for _, ship := range ships {
		if !flagged(ship) {
			continue
		}
		row.Flagged++
		switch ship.Status {
		case "moored":
			row.Moored++
		case "anchored":
			row.Anchored++
		case "under way":
			row.UnderWay++
		case "":
			row.Unstated++
		}
	}
	return row
}

func shipsOf(blips []picture.Blip) []picture.Blip {
	ships := []picture.Blip{}
	for _, blip := range blips {
		if blip.Domain == "ship" {
			ships = append(ships, blip)
		}
	}
	return ships
}

// AlertVolume counts what each threshold would flag among the ships.
func AlertVolume(blips []picture.Blip, now float64) []VolumeRow {
	ships, rows := shipsOf(blips), []VolumeRow{}
	for _, kmh := range speedThresholdsKmh {
		rows = append(rows, volumeRow(fmt.Sprintf("faster than %.0f km/h", kmh), ships,
			func(b picture.Blip) bool { return b.SpeedKmh != nil && *b.SpeedKmh > kmh }))
	}
	for _, minutes := range silenceThresholdsMin {
		rows = append(rows, volumeRow(fmt.Sprintf("silent for %.0f min", minutes), ships,
			func(b picture.Blip) bool { return now-b.Time > minutes*secondsPerMin }))
	}
	return append(rows, volumeRow("named 'my granny'", ships,
		func(b picture.Blip) bool { return strings.Contains(strings.ToLower(b.Name), granny) }))
}

// VolumeTable is the rows as text, in the columns the Python tool prints.
func VolumeTable(rows []VolumeRow) string {
	lines := []string{fmt.Sprintf("%-24s%8s%8s%8s%10s%11s", "rule", "flagged", "share", "moored", "anchored", "under way")}
	for _, row := range rows {
		share := fmt.Sprintf("%.1f%%", float64(row.Flagged)/float64(max(row.Of, 1))*100)
		lines = append(lines, fmt.Sprintf("%-24s%8d%8s%8d%10d%11d", row.Rule, row.Flagged, share, row.Moored, row.Anchored, row.UnderWay))
	}
	return strings.Join(lines, "\n")
}

// Case is one test: facts with a known right verdict, and what the app's own rules say about them.
type Case struct {
	Kind, Expected string
	Facts          []string
	AppVerdict     string
}

// caseMaker makes cases by putting a known fault into real ships from the recording.
type caseMaker struct {
	facts   reader.Facts
	now     float64
	fresh   []picture.Blip
	random  *rand.Rand
	perKind int
}

func (m caseMaker) pick(pool []picture.Blip, count int) []picture.Blip {
	shuffled := slices.Clone(pool)
	m.random.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
	return shuffled[:min(count, len(shuffled))]
}

func (m caseMaker) between(low, high float64) float64 { return low + m.random.Float64()*(high-low) }

func defaultRule(id string) []rules.Rule {
	for _, rule := range rules.Defaults().Rules {
		if rule.ID == id {
			return []rules.Rule{rule}
		}
	}
	return nil
}

func (m caseMaker) one(kind, expected string, blip picture.Blip, ruleID string) Case {
	matched := defaultRule(ruleID)
	return Case{kind, expected, m.facts.Blip(blip, matched, m.now, m.fresh), reader.BlipVerdict(blip, matched, m.now, m.fresh)}
}

// meeting is an encounter with b placed some meters north of a, both lying nearly still and just heard.
func (m caseMaker) meeting(kind, expected string, a, b picture.Blip, minutes, meters float64) Case {
	speed := meetingSpeed
	a.SpeedKmh, a.Time, a.Status = &speed, m.now-firstHeardAgo, "under way"
	b.Lat, b.Lon, b.SpeedKmh, b.Time, b.Status = a.Lat+meters/metersPerDeg, a.Lon, &speed, m.now-secondHeardAgo, "under way"
	shown := encounters.Shown{A: encounters.Side{ID: a.ID, Name: a.Name, Category: a.Category},
		B: encounters.Side{ID: b.ID, Name: b.Name, Category: b.Category}, Started: m.now - minutes*secondsPerMin, Last: m.now,
		Minutes: minutes, Lat: a.Lat, Lon: a.Lon, ClosestM: meters, CoastKm: m.facts.CoastKm(a.Lat, a.Lon), Likely: encounters.LikelyReason(a, b)}
	return Case{kind, expected, m.facts.Encounter(shown, &a, &b, m.now), reader.EncounterVerdict(shown)}
}

func keep(pool []picture.Blip, wanted func(picture.Blip) bool) []picture.Blip {
	kept := []picture.Blip{}
	for _, blip := range pool {
		if wanted(blip) {
			kept = append(kept, blip)
		}
	}
	return kept
}

// MakeCases builds the test cases. The same seed gives the same cases for the same recording.
func MakeCases(blips []picture.Blip, facts reader.Facts, now float64, perKind int, seed uint64) []Case {
	ships := shipsOf(blips)
	slices.SortFunc(ships, func(a, b picture.Blip) int { return strings.Compare(a.ID, b.ID) })
	fresh := keep(ships, func(b picture.Blip) bool { return now-b.Time <= freshSeconds })
	moving := keep(fresh, func(b picture.Blip) bool {
		return b.Status == "under way" && b.SpeedKmh != nil && *b.SpeedKmh >= slowestMoving && *b.SpeedKmh <= fastestMoving &&
			facts.CoastKm(b.Lat, b.Lon) >= nearCoastKm
	})
	berthed := keep(fresh, func(b picture.Blip) bool { return b.Status == "moored" || b.Status == "anchored" })
	busy := keep(moving, func(b picture.Blip) bool { return facts.Flow.Around(b.Lat, b.Lon).Passages >= busyPassages })
	openSea := keep(moving, func(b picture.Blip) bool {
		return (b.Category == "cargo" || b.Category == "tanker") && facts.CoastKm(b.Lat, b.Lon) >= openSeaKm
	})
	pilots := keep(ships, func(b picture.Blip) bool { return b.Category == "pilot" })
	m := caseMaker{facts, now, fresh, rand.New(rand.NewPCG(seed, seed)), perKind}

	cases := []Case{}
	for _, blip := range m.pick(moving, perKind) {
		speed := m.between(115, 180)
		blip.SpeedKmh = &speed
		cases = append(cases, m.one("impossible speed", reader.Glitch, blip, tooFastRule))
	}
	for _, blip := range m.pick(berthed, perKind) {
		blip.Time = now - m.between(65, 120)*secondsPerMin
		cases = append(cases, m.one("silent at a berth or anchorage", reader.Routine, blip, goneQuietRule))
	}
	for _, blip := range m.pick(busy, perKind) {
		blip.Time = now - m.between(65, 120)*secondsPerMin
		cases = append(cases, m.one("silent while under way on a busy lane", reader.Look, blip, goneQuietRule))
	}
	for _, blip := range m.pick(moving, perKind) {
		cases = append(cases, m.one("nothing odd (my granny)", reader.Routine, blip, ""))
	}
	someShips, somePilots := m.pick(moving, perKind), m.pick(pilots, perKind)
	for at := range min(len(someShips), len(somePilots)) {
		cases = append(cases, m.meeting("pilot boat alongside", reader.Routine, someShips[at], somePilots[at], m.between(12, 25), m.between(30, 150)))
	}
	pairs := m.pick(openSea, perKind*2)
	for at := 0; at+1 < len(pairs); at += 2 {
		cases = append(cases, m.meeting("two cargo ships together far out", reader.Look, pairs[at], pairs[at+1], m.between(30, 60), m.between(20, 60)))
	}
	return cases
}

package tools

import (
	"encoding/csv"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Tdude/blipwatch/internal/picture"
	"github.com/Tdude/blipwatch/internal/recording"
)

const (
	cellDegrees    = 0.25
	ownGapSeconds  = 60 // the status topic ticks every few seconds: longer silence means we were offline
	longestDelay   = 600
	gapsListed     = 20
	isoLayout      = "2006-01-02 15:04:05"
	secondsPerHour = 3600
)

// The seconds between two positions of the same vessel are counted in these groups.
var intervalLimits = []int64{15, 60, 180, 600, 3600}

type cell struct{ lat, lon float64 }

type cellSum struct {
	positions int
	vessels   map[int64]struct{}
}

// Summary is what a recording holds: volume, vessels, reporting intervals, the recorder's own
// outages and a coverage grid.
type Summary struct {
	kinds            map[string]int
	kindOrder        []string // as first seen
	shipTypes        map[int64]int64
	lastSeen         map[int64]int64 // vessel -> time of its last position
	intervals        map[string]int
	cells            map[cell]*cellSum
	ownGaps          [][2]float64
	disconnects      int
	invalidPositions int
	delays           map[int64]int // whole seconds between AIS time and our receipt
	first, last      *float64
}

// NewSummary is an empty summary.
func NewSummary() *Summary {
	return &Summary{kinds: map[string]int{}, shipTypes: map[int64]int64{}, lastSeen: map[int64]int64{}, intervals: map[string]int{},
		cells: map[cell]*cellSum{}, delays: map[int64]int{}}
}

func bucketLabel(seconds int64) string {
	for _, limit := range intervalLimits {
		if seconds <= limit {
			return fmt.Sprintf("<=%ds", limit)
		}
	}
	return fmt.Sprintf(">%ds", intervalLimits[len(intervalLimits)-1])
}

// cellOf is the south-west corner of the grid cell a position falls in.
func cellOf(lat, lon float64) cell {
	return cell{picture.Rounded(math.Floor(lat/cellDegrees)*cellDegrees, 6), picture.Rounded(math.Floor(lon/cellDegrees)*cellDegrees, 6)}
}

// Add takes one record in.
func (s *Summary) Add(record recording.Record) {
	received, isNumber := picture.Number(record.Received)
	kind, isText := record.Kind.(string)
	if !isNumber || !isText {
		return
	}
	if s.last != nil && received-*s.last > ownGapSeconds {
		s.ownGaps = append(s.ownGaps, [2]float64{*s.last, received})
	}
	if s.first == nil {
		s.first = &received
	}
	s.last = &received
	if _, seen := s.kinds[kind]; !seen {
		s.kindOrder = append(s.kindOrder, kind)
	}
	s.kinds[kind]++
	mmsi, isVessel := recording.Integer(record.MMSI)
	switch {
	case kind == recording.Connection:
		if record.Data["event"] == "disconnect" {
			s.disconnects++
		}
	case kind == recording.Metadata && isVessel:
		if shipType, isWhole := recording.Integer(record.Data["type"]); isWhole {
			s.shipTypes[mmsi] = shipType
		}
	case kind == recording.Location && isVessel:
		s.addLocation(received, mmsi, record.Data)
	}
}

func (s *Summary) addLocation(received float64, mmsi int64, data map[string]any) {
	previous, known := s.lastSeen[mmsi]
	if when, isWhole := recording.Integer(data["time"]); isWhole {
		s.delays[min(max(int64(received-float64(when)), -1), longestDelay)]++
		if known && when > previous {
			s.intervals[bucketLabel(when-previous)]++
		}
		s.lastSeen[mmsi] = max(when, previous)
	} else if !known {
		s.lastSeen[mmsi] = 0
	}
	lat, latOK := picture.Number(data["lat"])
	lon, lonOK := picture.Number(data["lon"])
	if !latOK || !lonOK || lat < -90 || lat > 90 || lon < -180 || lon > 180 { // AIS sends 91 and 181 for "not available"
		s.invalidPositions++
		return
	}
	at := cellOf(lat, lon)
	sum, found := s.cells[at]
	if !found {
		sum = &cellSum{vessels: map[int64]struct{}{}}
		s.cells[at] = sum
	}
	sum.positions++
	sum.vessels[mmsi] = struct{}{}
}

func (s *Summary) medianDelay() string {
	total, running := 0, 0
	seconds := make([]int64, 0, len(s.delays))
	for delay, n := range s.delays {
		seconds, total = append(seconds, delay), total+n
	}
	slices.Sort(seconds)
	for _, delay := range seconds {
		if running += s.delays[delay]; running*2 >= total {
			return strconv.FormatInt(delay, 10)
		}
	}
	return "None"
}

func iso(epoch float64) string {
	return time.Unix(int64(math.Floor(epoch)), 0).UTC().Format(isoLayout)
}

// decimal writes a number the way Python prints a float: 60 -> "60.0", 59.25 -> "59.25".
func decimal(v float64) string {
	text := strconv.FormatFloat(v, 'f', -1, 64)
	if !strings.Contains(text, ".") {
		text += ".0"
	}
	return text
}

func (s *Summary) sortedCells() []cell {
	cells := make([]cell, 0, len(s.cells))
	for at := range s.cells {
		cells = append(cells, at)
	}
	slices.SortFunc(cells, func(a, b cell) int {
		if a.lat != b.lat {
			return int(math.Copysign(1, a.lat-b.lat))
		}
		return int(math.Copysign(1, a.lon-b.lon))
	})
	return cells
}

func (s *Summary) messages() string {
	parts := make([]string, len(s.kindOrder))
	for at, kind := range s.kindOrder {
		parts[at] = fmt.Sprintf("'%s': %d", kind, s.kinds[kind])
	}
	return "{" + strings.Join(parts, ", ") + "}"
}

func (s *Summary) area() string {
	cells := s.sortedCells()
	lons := make([]float64, len(cells))
	for at, c := range cells {
		lons[at] = c.lon
	}
	return fmt.Sprintf("area:              lat %s to %s, lon %s to %s (%d cells of %s degrees)", decimal(cells[0].lat),
		decimal(cells[len(cells)-1].lat+cellDegrees), decimal(slices.Min(lons)), decimal(slices.Max(lons)+cellDegrees), len(cells),
		decimal(cellDegrees))
}

func (s *Summary) shipTypeTens() string {
	tens := map[int64]int{}
	for _, shipType := range s.shipTypes {
		tens[int64(math.Floor(float64(shipType)/10))*10]++
	}
	order := make([]int64, 0, len(tens))
	for ten := range tens {
		order = append(order, ten)
	}
	slices.Sort(order)
	parts := make([]string, len(order))
	for at, ten := range order {
		parts[at] = fmt.Sprintf("%d: %d", ten, tens[ten])
	}
	return "ship types (tens): " + strings.Join(parts, ", ")
}

// Report is the summary as text, line for line what the Python tool prints.
func (s *Summary) Report() string {
	if s.first == nil {
		return "no records"
	}
	hours := math.Max((*s.last-*s.first)/secondsPerHour, 1e-9)
	perHour := float64(s.kinds[recording.Location]) / hours
	lines := []string{
		fmt.Sprintf("period (UTC):      %s to %s (%.2f h)", iso(*s.first), iso(*s.last), hours),
		"messages:          " + s.messages(),
		fmt.Sprintf("positions/hour:    %s (projected %s per day)", Thousands(int64(math.RoundToEven(perHour))), Thousands(int64(math.RoundToEven(perHour*24)))),
		fmt.Sprintf("vessels seen:      %d with positions, %d with a ship type", len(s.lastSeen), len(s.shipTypes)),
		fmt.Sprintf("invalid positions: %d", s.invalidPositions),
		fmt.Sprintf("feed delay:        median %s s between AIS time and receipt", s.medianDelay()),
		fmt.Sprintf("own outages:       %d longer than %d s, %d disconnects", len(s.ownGaps), ownGapSeconds, s.disconnects),
	}
	for _, gap := range s.ownGaps[:min(len(s.ownGaps), gapsListed)] {
		lines = append(lines, fmt.Sprintf("  offline %s to %s (%.1f min)", iso(gap[0]), iso(gap[1]), (gap[1]-gap[0])/60))
	}
	if len(s.cells) > 0 {
		lines = append(lines, s.area())
	}
	total := 0
	for _, n := range s.intervals {
		total += n
	}
	labels := []string{}
	for _, limit := range intervalLimits {
		labels = append(labels, bucketLabel(limit))
	}
	labels = append(labels, bucketLabel(intervalLimits[len(intervalLimits)-1]+1))
	for at, label := range labels {
		labels[at] = fmt.Sprintf("%s %.1f%%", label, float64(s.intervals[label])/float64(max(total, 1))*100)
	}
	return strings.Join(append(lines, "time between a vessel's positions: "+strings.Join(labels, ", "), s.shipTypeTens()), "\n")
}

// WriteGrid writes the coverage grid as CSV: lat, lon, positions, vessels.
func (s *Summary) WriteGrid(to io.Writer) error {
	writer := csv.NewWriter(to)
	writer.UseCRLF = true // as Python's csv module writes
	rows := [][]string{{"lat", "lon", "positions", "vessels"}}
	for _, at := range s.sortedCells() {
		sum := s.cells[at]
		rows = append(rows, []string{decimal(at.lat), decimal(at.lon), strconv.Itoa(sum.positions), strconv.Itoa(len(sum.vessels))})
	}
	if err := writer.WriteAll(rows); err != nil {
		return err
	}
	return writer.Error()
}

// Summarise reads the recording in directory, prints the report to said, and writes the coverage
// grid to gridPath when one is given.
func Summarise(directory, gridPath string, said io.Writer, warn func(string, ...any)) error {
	files, err := recording.Files(directory)
	if err != nil {
		return err
	}
	summary := NewSummary()
	recording.Read(files, summary.Add, warn)
	fmt.Fprintln(said, summary.Report())
	if gridPath == "" {
		return nil
	}
	file, err := os.Create(gridPath)
	if err != nil {
		return err
	}
	if err := summary.WriteGrid(file); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}

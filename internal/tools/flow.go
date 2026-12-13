// Package tools holds the offline tools: what the program does with a recording instead of the live feed.
package tools

import (
	"fmt"
	"io"
	"strconv"

	"github.com/Tdude/blipwatch/internal/flow"
	"github.com/Tdude/blipwatch/internal/picture"
	"github.com/Tdude/blipwatch/internal/recording"
)

// Thousands writes a whole number with commas: 1234567 -> "1,234,567".
func Thousands(n int64) string {
	digits := strconv.FormatInt(n, 10)
	sign := ""
	if n < 0 {
		sign, digits = "-", digits[1:]
	}
	for at := len(digits) - 3; at > 0; at -= 3 {
		digits = digits[:at] + "," + digits[at:]
	}
	return sign + digits
}

// shipTypes is the ship type per vessel from a recording's metadata lines: a quick first pass.
func shipTypes(files []string, warn func(string, ...any)) map[int64]int {
	types := map[int64]int{}
	recording.ReadKinds(files, []string{recording.Metadata}, func(record recording.Record) {
		mmsi, isVessel := recording.Integer(record.MMSI)
		if kind, isType := recording.Integer(record.Data["type"]); isVessel && isType {
			types[mmsi] = int(kind)
		}
	}, warn)
	return types
}

// BuildFlow makes a flow grid from a recording. Vessels without a known type, and military ones
// unless showMilitary, are left out.
func BuildFlow(files []string, showMilitary bool, warn func(string, ...any)) *flow.Grid {
	types, grid := shipTypes(files, func(string, ...any) {}), flow.New()
	recording.ReadKinds(files, []string{recording.Location}, func(record recording.Record) {
		mmsi, isVessel := recording.Integer(record.MMSI)
		kind, known := types[mmsi]
		if !isVessel || !known || (kind == picture.MilitaryShipType && !showMilitary) {
			return
		}
		if position, usable := picture.ShipPosition(record.Data); usable {
			grid.Add("ship:"+strconv.FormatInt(mmsi, 10), picture.ShipCategory(&kind), position)
		}
	}, warn)
	return grid
}

// Flow builds the grid from the recording in directory, saves it to out, and says what it made.
func Flow(directory, out string, showMilitary bool, said io.Writer, warn func(string, ...any)) error {
	files, err := recording.Files(directory)
	if err != nil {
		return err
	}
	grid := BuildFlow(files, showMilitary, warn)
	if err := grid.Save(out); err != nil {
		return fmt.Errorf("could not write %s: %w", out, err)
	}
	seen := grid.View("")
	fmt.Fprintf(said, "%s positions over %.1f h -> %s lane cells, %s waiting cells in %s\n", Thousands(int64(grid.Positions())),
		grid.Hours(), Thousands(int64(len(seen.Moving))), Thousands(int64(len(seen.Dwell))), out)
	return nil
}

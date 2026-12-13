package flow

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"

	"github.com/Tdude/blipwatch/internal/picture"
)

// saved is the file, as the Python version writes it too. Moving rows are [group, i, j, sector,
// passages, summed east, summed north]; dwell rows are [group, i, j, minutes].
type saved struct {
	Version   int          `json:"version"`
	Cell      [2]float64   `json:"cell"`
	Positions int          `json:"positions"`
	Since     *float64     `json:"since"`
	Until     *float64     `json:"until"`
	Moving    [][7]float64 `json:"moving"`
	Dwell     [][4]float64 `json:"dwell"`
}

func (g *Grid) dump() saved {
	g.mu.Lock()
	defer g.mu.Unlock()
	file := saved{Version: version, Cell: [2]float64{CellLat, CellLon}, Positions: g.positions, Since: g.since,
		Until: g.until, Moving: make([][7]float64, 0, len(g.movingOrder)), Dwell: make([][4]float64, 0, len(g.dwellOrder))}
	for _, key := range g.movingOrder {
		sum := g.moving[key]
		file.Moving = append(file.Moving, [7]float64{float64(key.group), float64(key.i), float64(key.j),
			float64(key.sector), float64(sum.n), picture.Rounded(sum.vx, 1), picture.Rounded(sum.vy, 1)})
	}
	for _, key := range g.dwellOrder {
		file.Dwell = append(file.Dwell, [4]float64{float64(key.group), float64(key.i), float64(key.j), float64(g.dwell[key])})
	}
	return file
}

// Save writes the grid to path, by way of a temporary file so a crash never leaves half a file.
func (g *Grid) Save(path string) error {
	text, err := json.Marshal(g.dump())
	if err != nil {
		return fmt.Errorf("flow: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("flow: %w", err)
	}
	temporary := path + ".tmp"
	if err := os.WriteFile(temporary, text, 0o644); err != nil {
		return fmt.Errorf("flow: %w", err)
	}
	if err := os.Rename(temporary, path); err != nil {
		return fmt.Errorf("flow: %w", err)
	}
	return nil
}

func whole(numbers ...float64) bool {
	for _, n := range numbers {
		if n != math.Trunc(n) || math.Abs(n) > 1e9 {
			return false
		}
	}
	return true
}

func fromSaved(file saved) (*Grid, error) {
	if file.Version != version || file.Cell != [2]float64{CellLat, CellLon} {
		return nil, errors.New("made with another grid")
	}
	grid := New()
	for _, row := range file.Moving {
		if !whole(row[:5]...) || row[0] < 0 || int(row[0]) >= len(groups) || row[3] < 0 || row[3] >= sectors || row[4] < 0 {
			return nil, errors.New("a lane row that makes no sense")
		}
		grid.addPassage(movingKey{int(row[0]), int(row[1]), int(row[2]), int(row[3])}, movingSum{int(row[4]), row[5], row[6]})
	}
	for _, row := range file.Dwell {
		if !whole(row[:]...) || row[0] < 0 || int(row[0]) >= len(groups) || row[3] < 0 {
			return nil, errors.New("a waiting row that makes no sense")
		}
		grid.addDwell(dwellKey{int(row[0]), int(row[1]), int(row[2])}, int(row[3]))
	}
	grid.positions, grid.since, grid.until, grid.loadedUntil = file.Positions, file.Since, file.Until, file.Until
	return grid, nil
}

// Load reads the saved grid. A missing file gives an empty grid; so does one from another cell size
// or a broken one, and logf is told why.
func Load(path string, logf func(format string, args ...any)) *Grid {
	text, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return New()
	}
	var file saved
	if err == nil {
		err = json.Unmarshal(text, &file)
	}
	var grid *Grid
	if err == nil {
		grid, err = fromSaved(file)
	}
	if err != nil {
		logf("%s: starting an empty flow grid (%v)", path, err)
		return New()
	}
	return grid
}

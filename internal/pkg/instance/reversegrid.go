package instance

import (
	"sort"

	"github.com/assetto-corsa-web/accweb/internal/pkg/event"
)

// GridCar is one car of a grid; its start position is its index + 1.
type GridCar struct {
	CarID     int
	PlayerIDs []string
	Timed     bool
}

// QualifyingGrid builds the normal grid from a qualifying snapshot: timed cars first, then untimed cars,
// each part ordered by position, ties by car ID. Cars without any non-empty driver player ID are left out.
func QualifyingGrid(cars map[int]event.EventCarState) []GridCar {
	type sortable struct {
		GridCar
		pos int
	}

	list := make([]sortable, 0, len(cars))
	for id, c := range cars {
		var players []string
		for _, d := range c.Drivers {
			if d.PlayerID != "" {
				players = append(players, d.PlayerID)
			}
		}
		if len(players) == 0 {
			continue
		}
		list = append(list, sortable{GridCar: GridCar{CarID: id, PlayerIDs: players, Timed: c.BestLapMS > 0}, pos: c.Position})
	}

	sort.Slice(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if a.Timed != b.Timed {
			return a.Timed
		}
		if a.pos != b.pos {
			return a.pos < b.pos
		}
		return a.CarID < b.CarID
	})

	grid := make([]GridCar, len(list))
	for k, c := range list {
		grid[k] = c.GridCar
	}

	return grid
}

// ReverseGrid reverses the timed part of a qualifying grid and keeps the untimed cars behind it in their
// order. changed reports whether the order differs from the input (at least two timed cars).
func ReverseGrid(grid []GridCar) (reversed []GridCar, changed bool) {
	timed := 0
	for timed < len(grid) && grid[timed].Timed {
		timed++
	}

	reversed = make([]GridCar, len(grid))
	for k := 0; k < timed; k++ {
		reversed[k] = grid[timed-1-k]
	}
	copy(reversed[timed:], grid[timed:])

	return reversed, timed >= 2
}

// SegmentAccCfg returns the runtime config of a segment: the stored sessions [from:to] and the stored
// entrylist with defaultGridPosition set from grid. base is not modified.
func SegmentAccCfg(base AccConfigFiles, from, to int, grid []GridCar) AccConfigFiles {
	run := base
	run.Event.Sessions = append([]SessionSettings{}, base.Event.Sessions[from:to]...)

	var entries []EntrySettings
	if base.Entrylist.Entries != nil {
		entries = make([]EntrySettings, len(base.Entrylist.Entries), len(base.Entrylist.Entries)+len(grid))
		for k, e := range base.Entrylist.Entries {
			e.Drivers = append([]DriverSettings(nil), e.Drivers...)
			e.DefaultGridPosition = nil
			entries[k] = e
		}
	}

	assigned := make(map[int]bool, len(grid))
	for k, car := range grid {
		pos := k + 1
		idx := findEntry(entries, car.PlayerIDs)
		if idx >= 0 && !assigned[idx] {
			assigned[idx] = true
			entries[idx].DefaultGridPosition = &pos
			continue
		}
		if idx >= 0 {
			continue
		}

		drivers := make([]DriverSettings, len(car.PlayerIDs))
		for d, p := range car.PlayerIDs {
			drivers[d] = DriverSettings{PlayerID: p}
		}
		entries = append(entries, EntrySettings{Drivers: drivers, DefaultGridPosition: &pos})
		assigned[len(entries)-1] = true
	}

	run.Entrylist.Entries = entries

	return run
}

func findEntry(entries []EntrySettings, players []string) int {
	for k, e := range entries {
		for _, d := range e.Drivers {
			for _, p := range players {
				if d.PlayerID == p {
					return k
				}
			}
		}
	}

	return -1
}

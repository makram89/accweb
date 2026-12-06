package instance

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"sort"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/assetto-corsa-web/accweb/internal/pkg/event"
)

// ---- helpers (shared by the tests of this package) ----

type snapCar struct {
	id, pos, best int
	players       []string // nil: one default player ID "P<id>"; empty non-nil: no drivers
}

func sc(id, pos, best int, players ...string) snapCar {
	if len(players) == 0 {
		return snapCar{id: id, pos: pos, best: best}
	}
	return snapCar{id: id, pos: pos, best: best, players: players}
}

func scNoDriver(id, pos, best int) snapCar {
	return snapCar{id: id, pos: pos, best: best, players: []string{}}
}

func snapshot(cars ...snapCar) map[int]event.EventCarState {
	m := map[int]event.EventCarState{}
	for _, c := range cars {
		players := c.players
		if players == nil {
			players = []string{fmt.Sprintf("P%d", c.id)}
		}
		var drivers []event.EventInstanceLiveDriverBase
		if c.players != nil && len(players) == 0 {
			drivers = []event.EventInstanceLiveDriverBase{}
		}
		for _, p := range players {
			drivers = append(drivers, event.EventInstanceLiveDriverBase{PlayerID: p})
		}
		m[c.id] = event.EventCarState{Position: c.pos, BestLapMS: c.best, Drivers: drivers}
	}
	return m
}

func gc(id int, timed bool, players ...string) GridCar {
	if len(players) == 0 {
		players = []string{fmt.Sprintf("P%d", id)}
	}
	return GridCar{CarID: id, PlayerIDs: players, Timed: timed}
}

func norm(g []GridCar) []GridCar {
	if g == nil {
		return []GridCar{}
	}
	return g
}

func ptr[T any](v T) *T { return &v }

// S1: reverse grid order from the qualifying snapshot
func TestS1_ReverseGrid(t *testing.T) {
	full := []snapCar{}
	wantFull := []GridCar{}
	for i := 1; i <= 82; i++ {
		full = append(full, sc(1000+i, i, 90000+i))
	}
	for i := 82; i >= 1; i-- {
		wantFull = append(wantFull, gc(1000+i, true))
	}

	tests := []struct {
		name    string
		cars    []snapCar
		want    []GridCar
		changed bool
	}{
		{"all timed", []snapCar{sc(1001, 1, 90000), sc(1002, 2, 91000), sc(1003, 3, 92000)},
			[]GridCar{gc(1003, true), gc(1002, true), gc(1001, true)}, true},
		{"timed and untimed", []snapCar{sc(1001, 1, 90000), sc(1002, 2, 91000), sc(1003, 3, 0), sc(1004, 4, 0)},
			[]GridCar{gc(1002, true), gc(1001, true), gc(1003, false), gc(1004, false)}, true},
		{"one timed", []snapCar{sc(1001, 1, 90000), sc(1002, 2, 0)},
			[]GridCar{gc(1001, true), gc(1002, false)}, false},
		{"none timed", []snapCar{sc(1001, 1, 0), sc(1002, 2, 0)},
			[]GridCar{gc(1001, false), gc(1002, false)}, false},
		{"empty", nil, []GridCar{}, false},
		{"car without driver", []snapCar{sc(1001, 1, 90000), scNoDriver(1002, 2, 91000), sc(1003, 3, 92000)},
			[]GridCar{gc(1003, true), gc(1001, true)}, true},
		{"position tie", []snapCar{sc(1002, 1, 90000), sc(1001, 1, 90000), sc(1003, 2, 91000)},
			[]GridCar{gc(1003, true), gc(1002, true), gc(1001, true)}, true},
		{"multi-driver car", []snapCar{sc(1001, 1, 90000, "S1", "S2"), sc(1002, 2, 91000, "S3")},
			[]GridCar{gc(1002, true, "S3"), gc(1001, true, "S1", "S2")}, true},
		{"full grid", full, wantFull, true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, changed := ReverseGrid(QualifyingGrid(snapshot(tc.cars...)))
			assert.Equal(t, norm(tc.want), norm(got))
			assert.Equal(t, tc.changed, changed)
		})
	}
}

// S2: grid invariants for any snapshot [property]
func TestS2_GridInvariants(t *testing.T) {
	rng := rand.New(rand.NewSource(20261202))
	positions := []int{0, -1, -7, 1, 2, 3, 5, 5, 40, math.MaxInt32}
	bests := []int{-1, -90000, 0, 0, 80000, 91000, 91000, math.MaxInt64 - 1, math.MaxInt64}
	playerPool := []string{"", "S1", "S2", "S3", "ü-ñ-日本", "a\x00b", "\x00", "S76561198000000000"}

	for n := 0; n < 500; n++ {
		count := rng.Intn(121)
		if n == 0 {
			count = 0
		}
		cars := map[int]event.EventCarState{}
		for id := 1; id <= count; id++ {
			var drivers []event.EventInstanceLiveDriverBase
			switch rng.Intn(4) {
			case 0: // nil
			case 1:
				drivers = []event.EventInstanceLiveDriverBase{}
			default:
				for d := 0; d < 1+rng.Intn(3); d++ {
					drivers = append(drivers, event.EventInstanceLiveDriverBase{PlayerID: playerPool[rng.Intn(len(playerPool))]})
				}
			}
			cars[id*3] = event.EventCarState{
				Position:  positions[rng.Intn(len(positions))],
				BestLapMS: bests[rng.Intn(len(bests))],
				Drivers:   drivers,
			}
		}

		// oracle
		type oc struct{ id, pos int }
		var timed, untimed []oc
		for id, c := range cars {
			has := false
			for _, d := range c.Drivers {
				if d.PlayerID != "" {
					has = true
				}
			}
			if !has {
				continue
			}
			if c.BestLapMS > 0 {
				timed = append(timed, oc{id, c.Position})
			} else {
				untimed = append(untimed, oc{id, c.Position})
			}
		}
		less := func(s []oc) func(i, j int) bool {
			return func(i, j int) bool {
				if s[i].pos != s[j].pos {
					return s[i].pos < s[j].pos
				}
				return s[i].id < s[j].id
			}
		}
		sort.Slice(timed, less(timed))
		sort.Slice(untimed, less(untimed))
		var wantQ, wantR []int
		for _, c := range timed {
			wantQ = append(wantQ, c.id)
		}
		for i := len(timed) - 1; i >= 0; i-- {
			wantR = append(wantR, timed[i].id)
		}
		for _, c := range untimed {
			wantQ = append(wantQ, c.id)
			wantR = append(wantR, c.id)
		}

		ids := func(g []GridCar) []int {
			r := []int{}
			for _, c := range g {
				r = append(r, c.CarID)
			}
			return r
		}
		norm0 := func(s []int) []int {
			if s == nil {
				return []int{}
			}
			return s
		}

		var q1, q2, r1, r2 []GridCar
		var ch1, ch2 bool
		assert.NotPanics(t, func() {
			q1 = QualifyingGrid(cars)
			r1, ch1 = ReverseGrid(q1)
			q2 = QualifyingGrid(cars)
			r2, ch2 = ReverseGrid(q2)
		}, "case %d", n)

		assert.Equal(t, norm0(wantQ), ids(q1), "qualifying order, case %d", n)
		assert.Equal(t, norm0(wantR), ids(r1), "reverse order, case %d", n)
		assert.Equal(t, norm(q1), norm(q2), "deterministic qualifying, case %d", n)
		assert.Equal(t, norm(r1), norm(r2), "deterministic reverse, case %d", n)
		assert.Equal(t, len(timed) >= 2, ch1, "changed, case %d", n)
		assert.Equal(t, ch1, ch2)
		for _, g := range r1 {
			assert.NotEmpty(t, g.PlayerIDs)
		}
	}
}

// ---- S3: runtime config of a segment ----

func sessions(layout string) []SessionSettings {
	var s []SessionSettings
	for i, c := range layout {
		if c == ' ' || c == '*' {
			continue
		}
		s = append(s, SessionSettings{SessionType: string(c), SessionDurationMinutes: 10 + len(s), HourOfDay: i})
	}
	return s
}

func entry(race int, players ...string) EntrySettings {
	e := EntrySettings{RaceNumber: ptr(race), OverrideDriverInfo: 1}
	for _, p := range players {
		e.Drivers = append(e.Drivers, DriverSettings{PlayerID: p, FirstName: ptr("F" + p)})
	}
	return e
}

func baseCfg(layout string, entries ...EntrySettings) AccConfigFiles {
	return AccConfigFiles{
		Configuration: ConfigurationJson{ConfigVersion: 1, UdpPort: 9231, TcpPort: 9232, MaxConnections: 20},
		Settings:      SettingsJson{ConfigVersion: 1, ServerName: "srv", Password: "pw", CarGroup: "GT3"},
		Event: EventJson{
			ConfigVersion: 1, Track: "monza", PreRaceWaitingTimeSeconds: 15, AmbientTemp: 22, Rain: 0.2,
			Sessions: sessions(layout), PostQualySeconds: 10,
		},
		EventRules:  EventRulesJson{ConfigVersion: 1, PitWindowLengthSec: 600, TyreSetCount: 4},
		Entrylist:   EntrylistJson{ConfigVersion: 1, Entries: entries},
		Bop:         BopJson{ConfigVersion: 1, Entries: []BopSettings{{Track: "monza", CarModel: 1, BallastKg: 5}}},
		AssistRules: AssistRulesJson{ConfigVersion: 1, DisableIdealLine: 1},
	}
}

func withGrid(e EntrySettings, pos int) EntrySettings {
	e.DefaultGridPosition = ptr(pos)
	return e
}

func TestS3_SegmentAccCfg(t *testing.T) {
	type row struct {
		name     string
		base     func() AccConfigFiles
		from, to int
		grid     []GridCar
		want     func() AccConfigFiles
	}

	// segment is the expected config: stored sessions [from:to], with a 1 minute Practice in front when the
	// first one is a race (values written out, not taken from the code under test).
	segment := func(b AccConfigFiles, from, to int, entries []EntrySettings) AccConfigFiles {
		stored := b.Event.Sessions[from:to]
		out := []SessionSettings{}
		if stored[0].SessionType == "R" {
			out = append(out, SessionSettings{
				HourOfDay: stored[0].HourOfDay, DayOfWeekend: stored[0].DayOfWeekend,
				TimeMultiplier: stored[0].TimeMultiplier, SessionType: "P", SessionDurationMinutes: 1})
		}
		b.Event.Sessions = append(out, stored...)
		b.Entrylist.Entries = entries
		return b
	}
	forced := func(v int) func() AccConfigFiles {
		return func() AccConfigFiles { b := baseCfg("Q R R", entry(1, "S1")); b.Entrylist.ForceEntryList = v; return b }
	}

	rows := []row{
		{"RG segment", func() AccConfigFiles { return baseCfg("Q R R") }, 2, 3, nil,
			func() AccConfigFiles { return segment(baseCfg("Q R R"), 2, 3, nil) }},
		{"rest segment", func() AccConfigFiles { return baseCfg("Q R R R R") }, 3, 5, nil,
			func() AccConfigFiles { return segment(baseCfg("Q R R R R"), 3, 5, nil) }},
		{"rest segment with qualifying", func() AccConfigFiles { return baseCfg("Q R Q R") }, 2, 4, nil,
			func() AccConfigFiles { return segment(baseCfg("Q R Q R"), 2, 4, nil) }},
		{"entry matched",
			func() AccConfigFiles { return baseCfg("Q R R", entry(3, "S0"), entry(7, "S1")) }, 2, 3,
			[]GridCar{gc(1, true, "S0"), gc(2, true, "S1")},
			func() AccConfigFiles {
				return segment(baseCfg("Q R R"), 2, 3, []EntrySettings{withGrid(entry(3, "S0"), 1), withGrid(entry(7, "S1"), 2)})
			}},
		{"matched by second driver",
			func() AccConfigFiles { return baseCfg("Q R R", entry(5, "S9", "S2")) }, 2, 3,
			[]GridCar{gc(1, true, "S2")},
			func() AccConfigFiles {
				return segment(baseCfg("Q R R"), 2, 3, []EntrySettings{withGrid(entry(5, "S9", "S2"), 1)})
			}},
		{"no stored entry",
			func() AccConfigFiles { return baseCfg("Q R R", entry(1, "S1"), entry(2, "S2")) }, 2, 3,
			[]GridCar{gc(1, true, "S1"), gc(2, true, "S2"), gc(3, true, "S3")},
			func() AccConfigFiles {
				return segment(baseCfg("Q R R"), 2, 3, []EntrySettings{
					withGrid(entry(1, "S1"), 1), withGrid(entry(2, "S2"), 2),
					{Drivers: []DriverSettings{{PlayerID: "S3"}}, DefaultGridPosition: ptr(3)},
				})
			}},
		{"stale stored grid position",
			func() AccConfigFiles { return baseCfg("Q R R", withGrid(entry(8, "S8"), 5), entry(1, "S1")) }, 2, 3,
			[]GridCar{gc(1, true, "S1")},
			func() AccConfigFiles {
				return segment(baseCfg("Q R R"), 2, 3, []EntrySettings{entry(8, "S8"), withGrid(entry(1, "S1"), 1)})
			}},
		{"forceEntryList 0", forced(0), 2, 3, nil,
			func() AccConfigFiles { b := forced(0)(); return segment(b, 2, 3, b.Entrylist.Entries) }},
		{"forceEntryList 1", forced(1), 2, 3, nil,
			func() AccConfigFiles { b := forced(1)(); return segment(b, 2, 3, b.Entrylist.Entries) }},
	}

	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			in := r.base()
			got := SegmentAccCfg(in, r.from, r.to, r.grid)

			assert.Equal(t, r.want(), got)
			assert.Equal(t, r.base(), in, "stored value passed in must stay unchanged (deep)")

			raw, err := json.Marshal(got)
			assert.NoError(t, err)
			assert.NotContains(t, string(raw), "reverseGridSessions")
			for _, s := range got.Event.Sessions {
				assert.Contains(t, []string{"P", "Q", "R"}, s.SessionType)
			}
		})
	}
}

func TestS3_SegmentFiller(t *testing.T) {
	timed := func(layout string) AccConfigFiles {
		b := baseCfg(layout)
		for k := range b.Event.Sessions {
			b.Event.Sessions[k].DayOfWeekend = 1 + k
			b.Event.Sessions[k].TimeMultiplier = 5 + k
		}
		return b
	}

	t.Run("filler before a race", func(t *testing.T) {
		got := SegmentAccCfg(timed("Q R R"), 2, 3, nil).Event.Sessions
		require.Len(t, got, 2)
		assert.Equal(t, "P", got[0].SessionType)
		assert.Equal(t, 1, got[0].SessionDurationMinutes)
		assert.Equal(t, "R", got[1].SessionType)
	})

	t.Run("filler values come from the first race", func(t *testing.T) {
		b := timed("Q R P R")
		got := SegmentAccCfg(b, 1, 4, nil).Event.Sessions
		require.Len(t, got, 4)
		race := b.Event.Sessions[1]
		assert.Equal(t, SessionSettings{HourOfDay: race.HourOfDay, DayOfWeekend: race.DayOfWeekend,
			TimeMultiplier: race.TimeMultiplier, SessionType: "P", SessionDurationMinutes: 1}, got[0])
		assert.NotEqual(t, b.Event.Sessions[3].TimeMultiplier, got[0].TimeMultiplier)
	})

	t.Run("rest segment starting with a race", func(t *testing.T) {
		got := SegmentAccCfg(timed("Q R R R"), 2, 4, nil).Event.Sessions
		require.Len(t, got, 3)
		assert.Equal(t, []string{"P", "R", "R"}, []string{got[0].SessionType, got[1].SessionType, got[2].SessionType})
	})

	for _, layout := range []string{"P R R", "Q R R"} {
		t.Run("no filler when the segment starts with "+layout[:1], func(t *testing.T) {
			b := timed(layout)
			got := SegmentAccCfg(b, 0, 3, nil).Event.Sessions
			assert.Equal(t, b.Event.Sessions, got)
		})
	}

	t.Run("filler is never a Qualifying", func(t *testing.T) {
		for _, s := range SegmentAccCfg(timed("Q R"), 1, 2, nil).Event.Sessions {
			assert.NotEqual(t, "Q", s.SessionType)
		}
	})

	t.Run("stored sessions unchanged", func(t *testing.T) {
		b := timed("Q R R")
		SegmentAccCfg(b, 2, 3, nil)
		assert.Equal(t, timed("Q R R"), b)
	})

	t.Run("forceEntryList stays as stored", func(t *testing.T) {
		b := baseCfg("Q R R", entry(1, "S1"))
		got := SegmentAccCfg(b, 2, 3, []GridCar{gc(1, true, "S1")})
		assert.Equal(t, 0, got.Entrylist.ForceEntryList)
	})
}

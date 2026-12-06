package reversegrid

// Scenario map: S6 (which session change starts an RG segment) and S7 (restart lifecycle) are tested below.
// S8 is the manual live-server check (design.md "Manual live-server check"), not automated.
// S9 is the smoke scenario: SMOKE_CMD (`go build ./internal/pkg/...`) proves the package and its
// registration in events.InitializeAll compile; no test code is needed.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sirupsen/logrus"
	logrustest "github.com/sirupsen/logrus/hooks/test"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/assetto-corsa-web/accweb/internal/pkg/cfg"
	"github.com/assetto-corsa-web/accweb/internal/pkg/event"
	"github.com/assetto-corsa-web/accweb/internal/pkg/helper"
	"github.com/assetto-corsa-web/accweb/internal/pkg/instance"
	"github.com/assetto-corsa-web/accweb/internal/pkg/server_manager"
)

var rowSeq int64

// ---- fixtures ----

func timedCar(pos, best int, player string) event.EventCarState {
	return event.EventCarState{Position: pos, BestLapMS: best,
		Drivers: []event.EventInstanceLiveDriverBase{{PlayerID: player}}}
}

// snapshots by name. A: 3 timed cars; B: 3 other timed cars; one: 1 timed + 1 untimed; race: live state of a
// race session (must never be used as qualifying grid).
var snapshots = map[string]map[int]event.EventCarState{
	"A":    {1001: timedCar(1, 90000, "P1001"), 1002: timedCar(2, 91000, "P1002"), 1003: timedCar(3, 92000, "P1003")},
	"B":    {2001: timedCar(1, 80000, "P2001"), 2002: timedCar(2, 81000, "P2002"), 2003: timedCar(3, 82000, "P2003")},
	"one":  {1001: timedCar(1, 90000, "P1001"), 1002: timedCar(2, 0, "P1002")},
	"race": {9001: timedCar(1, 70000, "P9001"), 9002: timedCar(2, 71000, "P9002"), 9003: timedCar(3, 72000, "P9003")},
}

const (
	revA = "P1003 P1002 P1001"
	nrmA = "P1001 P1002 P1003"
	revB = "P2003 P2002 P2001"
)

func writeServer(t *testing.T, root, id, layout string) {
	t.Helper()
	dir := filepath.Join(root, id)
	require.NoError(t, os.MkdirAll(dir, 0755))

	var sessions []instance.SessionSettings
	var marks []int
	for _, tok := range strings.Fields(layout) {
		if strings.HasSuffix(tok, "*") {
			marks = append(marks, len(sessions))
		}
		sessions = append(sessions, instance.SessionSettings{
			SessionType: string(tok[0]), SessionDurationMinutes: 10 + len(sessions)})
	}

	aw := instance.AccWebConfigJson{ID: id, Settings: instance.AccWebSettingsJson{ReverseGridSessions: marks}}
	for name, obj := range map[string]interface{}{
		"accwebConfig.json": aw, "configuration.json": instance.ConfigurationJson{},
		"settings.json": instance.SettingsJson{}, "event.json": instance.EventJson{Sessions: sessions},
		"eventRules.json": instance.EventRulesJson{}, "entrylist.json": instance.EntrylistJson{},
		"bop.json": instance.BopJson{}, "assistRules.json": instance.AssistRulesJson{},
	} {
		require.NoError(t, helper.SaveToPath(dir, name, obj))
	}
}

// ---- call recorder ----

type recorder struct {
	mu    sync.Mutex
	calls []string
	cur   int64
	label map[string]string // server ID -> "A" / "B"
	// startErr is returned by the segment start
	startErr error
}

func (r *recorder) add(i *instance.Instance, what string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	pre := ""
	if l := r.label[i.GetID()]; l != "A" {
		pre = l + ":"
	}
	r.calls = append(r.calls, fmt.Sprintf("%d:%s%s", atomic.LoadInt64(&r.cur), pre, what))
}

func (r *recorder) install(t *testing.T) {
	oldStop, oldStart, oldSeg := stopInstance, startInstance, startInstanceWithAccCfg
	t.Cleanup(func() { stopInstance, startInstance, startInstanceWithAccCfg = oldStop, oldStart, oldSeg })

	stopInstance = func(i *instance.Instance) error { r.add(i, "Stop"); return nil }
	startInstance = func(i *instance.Instance) error { r.add(i, "Start"); return nil }
	startInstanceWithAccCfg = func(i *instance.Instance, run instance.AccConfigFiles) error {
		r.add(i, "Seg"+describe(run))
		return r.startErr
	}
}

// describe renders a segment config: the stored session indices (session duration = 10 + index) and the
// player IDs by defaultGridPosition. A leading "F" marks the filler Practice.
func describe(run instance.AccConfigFiles) string {
	var idx []int
	filler := ""
	for k, s := range run.Event.Sessions {
		if k == 0 && s.SessionType == "P" && s.SessionDurationMinutes == instance.FillerPracticeMinutes {
			filler = "F" // 1 minute Practice put in front by SegmentAccCfg
			continue
		}
		idx = append(idx, s.SessionDurationMinutes-10)
	}
	rng := fmt.Sprintf("%s[%d]", filler, idx[0])
	if len(idx) > 1 {
		rng = fmt.Sprintf("%s[%d..%d]", filler, idx[0], idx[len(idx)-1])
	}
	type pp struct {
		pos int
		id  string
	}
	var ps []pp
	for _, e := range run.Entrylist.Entries {
		if e.DefaultGridPosition != nil {
			ps = append(ps, pp{*e.DefaultGridPosition, e.Drivers[0].PlayerID})
		}
	}
	sort.Slice(ps, func(i, j int) bool { return ps[i].pos < ps[j].pos })
	var ids []string
	for _, p := range ps {
		ids = append(ids, p.id)
	}
	return "(" + rng + " " + strings.Join(ids, " ") + ")"
}

// ---- event DSL ----
// "Q->R" / "Q->R:B" (snapshot B) / "->R" (first line after boot) / "phase" (race phase "session") /
// "pphase" (the same for Practice) / "reset" / "stopped"; "@B" targets server B.

func eib(id string) event.EventInstanceBase {
	return event.NewEventInstanceBase(id, "srv", "monza", 9232, 9231, 0)
}

func eb(name string) event.EventBase { return event.EventBase{Name: name, Timestamp: time.Now()} }

var sessionNames = map[string]string{"": "", "P": "Practice", "Q": "Qualifying", "R": "Race"}

func buildEvent(step string, ids map[string]string) event.Eventer {
	target := "A"
	if k := strings.Index(step, "@"); k >= 0 {
		target, step = step[k+1:], step[:k]
	}
	id := ids[target]

	switch {
	case step == "phase":
		return event.NewEventInstanceLive(eb("instance_live_session_phase_changed"), eib(id),
			event.EventInstanceLiveSessionPhaseChanged{Session: "Race", Phase: "session", Remaining: 100})
	case step == "pphase":
		return event.NewEventInstanceLive(eb("instance_live_session_phase_changed"), eib(id),
			event.EventInstanceLiveSessionPhaseChanged{Session: "Practice", Phase: "session", Remaining: 100})
	case step == "reset":
		return event.NewEventInstanceLive(eb("instance_live_reseting_race_weekend"), eib(id),
			event.EventInstanceLiveResetingRaceWeekend{Live: snapshots["race"]})
	case step == "stopped":
		return event.EventInstanceStopped{EventBase: eb("instance_stopped"), EventInstanceBase: eib(id)}
	}

	snap := ""
	if k := strings.Index(step, ":"); k >= 0 {
		snap, step = step[k+1:], step[:k]
	}
	parts := strings.Split(step, "->")
	old, nw := parts[0], parts[1]
	live := snapshots["race"]
	if old == "Q" {
		if snap == "" {
			snap = "A"
		}
		live = snapshots[snap]
	}
	return event.NewEventInstanceLive(eb("instance_live_session_changed"), eib(id),
		event.EventInstanceLiveSessionChanged{OldSession: sessionNames[old], Session: sessionNames[nw], Live: live})
}

// run sets up servers (A with layout, B with the same layout), feeds the steps and returns "idx:call" entries,
// the log entries and the server ID of A.
func run(t *testing.T, layout string, steps []string, startErr error) ([]string, *logrustest.Hook, string) {
	t.Helper()
	root := t.TempDir()
	n := atomic.AddInt64(&rowSeq, 1)
	ids := map[string]string{"A": fmt.Sprintf("srvA%d", n), "B": fmt.Sprintf("srvB%d", n)}
	writeServer(t, root, ids["A"], layout)
	writeServer(t, root, ids["B"], layout)

	sm := server_manager.New(&cfg.Config{ConfigPath: root})
	require.NoError(t, sm.LoadAll())
	Register(sm)

	rec := &recorder{label: map[string]string{ids["A"]: "A", ids["B"]: "B"}, startErr: startErr}
	rec.install(t)

	hook := logrustest.NewGlobal()
	t.Cleanup(func() { logrus.StandardLogger().ReplaceHooks(make(logrus.LevelHooks)) })

	for k, step := range steps {
		atomic.StoreInt64(&rec.cur, int64(k))
		handleEvent(buildEvent(step, ids))
		time.Sleep(25 * time.Millisecond) // Stop/Start run in goroutines
	}
	time.Sleep(50 * time.Millisecond)

	rec.mu.Lock()
	defer rec.mu.Unlock()
	return append([]string{}, rec.calls...), hook, ids["A"]
}

func flat(calls []string) []string {
	out := []string{}
	for _, c := range calls {
		out = append(out, c[strings.Index(c, ":")+1:])
	}
	return out
}

func hasLog(h *logrustest.Hook, lvl logrus.Level, id string) bool {
	for _, e := range h.AllEntries() {
		if e.Level != lvl {
			continue
		}
		if id == "" || e.Data["server_id"] == id {
			return true
		}
	}
	return false
}

// S6: which session change starts an RG segment
func TestS6_TriggerSessionChange(t *testing.T) {
	tests := []struct {
		name   string
		layout string
		steps  []string
		want   []string // "stepIndex:call"
		warn   bool
	}{
		{"standard", "Q R R*", []string{"Q->R", "R->R", "stopped"},
			[]string{"1:Stop", "2:Seg(F[2] " + revA + ")"}, false},
		{"right after qualifying", "Q R*", []string{"Q->R", "stopped"},
			[]string{"0:Stop", "1:Seg(F[1] " + revA + ")"}, false},
		{"with practice", "P Q R R* R", []string{"P->Q", "Q->R", "R->R", "stopped"},
			[]string{"2:Stop", "3:Seg(F[3] " + revA + ")"}, false},
		{"boot line tolerated", "Q R R*", []string{"->Q", "Q->R", "R->R", "stopped"},
			[]string{"2:Stop", "3:Seg(F[2] " + revA + ")"}, false},
		{"two qualifyings", "Q Q R*", []string{"Q->Q", "Q->R:B", "stopped"},
			[]string{"1:Stop", "2:Seg(F[2] " + revB + ")"}, false},
		{"next weekend", "Q R R*", []string{"Q->R:one", "R->R", "reset", "Q->R", "R->R", "stopped"},
			[]string{"4:Stop", "5:Seg(F[2] " + revA + ")"}, false},
		{"no marks", "Q R R", []string{"Q->R", "R->R", "stopped"}, []string{}, false},
		{"order unchanged", "Q R R*", []string{"Q->R:one", "R->R", "stopped"}, []string{}, false},
		// accweb restarted mid-weekend: the tracker starts at -1, so two R->R lines reach the marked race
		{"no snapshot", "Q R R*", []string{"R->R", "R->R", "stopped"}, []string{}, true},
		{"first session of a segment", "Q R R*", []string{"Q->R", "R->R", "stopped", "->R", "stopped"},
			[]string{"1:Stop", "2:Seg(F[2] " + revA + ")"}, false},
		{"RG in rest segment", "Q R R* R R*",
			[]string{"Q->R", "R->R", "stopped", "phase", "reset", "stopped", "->R", "R->R", "stopped"},
			[]string{"1:Stop", "2:Seg(F[2] " + revA + ")", "4:Stop", "5:Seg(F[3..4] " + nrmA + ")",
				"7:Stop", "8:Seg(F[4] " + revA + ")"}, false},
		// the filler Practice rolls into the segment race: that is no new restart
		{"filler Practice to race, no second restart", "Q R R*",
			[]string{"Q->R", "R->R", "stopped", "->P", "P->R", "pphase", "phase"},
			[]string{"1:Stop", "2:Seg(F[2] " + revA + ")"}, false},
		// the next stored session (2) is marked too: P->R must not be taken for it
		{"filler Practice to race, next session marked", "Q R* R*",
			[]string{"Q->R", "stopped", "->P", "P->R"},
			[]string{"0:Stop", "1:Seg(F[1] " + revA + ")"}, false},
		// stored index after Practice -> Race: the marked race is stored index 4, local index 2 (filler + 3 + 4)
		{"stored indexes after filler Practice to race", "Q R R* R R*",
			[]string{"Q->R", "R->R", "stopped", "phase", "reset", "stopped", "->P", "P->R", "R->R", "stopped"},
			[]string{"1:Stop", "2:Seg(F[2] " + revA + ")", "4:Stop", "5:Seg(F[3..4] " + nrmA + ")",
				"8:Stop", "9:Seg(F[4] " + revA + ")"}, false},
		// a rest segment without filler (starts with Q) keeps working as before
		{"rest segment starting with Q", "Q R* Q R R*",
			[]string{"Q->R", "stopped", "phase", "reset", "stopped", "->Q", "Q->R", "R->R", "stopped"},
			[]string{"0:Stop", "1:Seg(F[1] " + revA + ")", "3:Stop", "4:Seg([2..4] " + nrmA + ")",
				"7:Stop", "8:Seg(F[4] " + revA + ")"}, false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { // S6
			calls, hook, id := run(t, tc.layout, tc.steps, nil)
			assert.Equal(t, tc.want, append([]string{}, calls...))
			if tc.warn {
				assert.True(t, hasLog(hook, logrus.WarnLevel, ""), "warning expected (id %s)", id)
			}
		})
	}
}

// S7: restart lifecycle over event sequences
func TestS7_RestartLifecycle(t *testing.T) {
	std := []string{"Q->R", "R->R", "stopped", "phase", "reset", "stopped"}
	tests := []struct {
		name     string
		layout   string
		steps    []string
		want     []string
		startErr error
	}{
		{"standard", "Q R R*", std, []string{"Stop", "Seg(F[2] " + revA + ")", "Stop", "Start"}, nil},
		{"two RG races", "Q R R* R R*",
			[]string{"Q->R", "R->R", "stopped", "phase", "reset", "stopped", "->R", "R->R", "stopped", "phase", "reset", "stopped"},
			[]string{"Stop", "Seg(F[2] " + revA + ")", "Stop", "Seg(F[3..4] " + nrmA + ")", "Stop",
				"Seg(F[4] " + revA + ")", "Stop", "Start"}, nil},
		{"two RG races with filler Practice lines", "Q R R* R R*",
			[]string{"Q->R", "R->R", "stopped", "->P", "P->R", "pphase", "phase", "reset", "stopped", "->P", "P->R",
				"R->R", "stopped", "->P", "P->R", "phase", "reset", "stopped"},
			[]string{"Stop", "Seg(F[2] " + revA + ")", "Stop", "Seg(F[3..4] " + nrmA + ")", "Stop",
				"Seg(F[4] " + revA + ")", "Stop", "Start"}, nil},
		{"rest segment after the RG race", "Q R R* R",
			[]string{"Q->R", "R->R", "stopped", "->P", "P->R", "phase", "reset", "stopped"},
			[]string{"Stop", "Seg(F[2] " + revA + ")", "Stop", "Seg(F[3] " + nrmA + ")"}, nil},
		{"filler Practice phase does not count as race", "Q R R*",
			[]string{"Q->R", "R->R", "stopped", "->P", "pphase", "reset"},
			[]string{"Stop", "Seg(F[2] " + revA + ")"}, nil},
		{"RG races back to back", "Q R* R*",
			[]string{"Q->R", "stopped", "phase", "reset", "stopped", "phase", "reset", "stopped"},
			[]string{"Stop", "Seg(F[1] " + revA + ")", "Stop", "Seg(F[2] " + revA + ")", "Stop", "Start"}, nil},
		{"new qualifying in rest", "Q R* Q R*",
			[]string{"Q->R:A", "stopped", "phase", "reset", "stopped", "->Q", "Q->R:B", "stopped", "phase", "reset", "stopped"},
			[]string{"Stop", "Seg(F[1] " + revA + ")", "Stop", "Seg([2..3] " + nrmA + ")", "Stop",
				"Seg(F[3] " + revB + ")", "Stop", "Start"}, nil},
		{"duplicate line", "Q R R*", []string{"Q->R", "R->R", "R->R", "stopped"},
			[]string{"Stop", "Seg(F[2] " + revA + ")"}, nil},
		{"reset before the race started", "Q R R*", []string{"Q->R", "R->R", "stopped", "reset"},
			[]string{"Stop", "Seg(F[2] " + revA + ")"}, nil},
		{"manual stop in a segment", "Q R R*", []string{"Q->R", "R->R", "stopped", "stopped", "phase", "reset"},
			[]string{"Stop", "Seg(F[2] " + revA + ")"}, nil},
		{"start fails", "Q R R*", []string{"Q->R", "R->R", "stopped", "phase", "reset"},
			[]string{"Stop", "Seg(F[2] " + revA + ")"}, errors.New("boom")},
		{"no marks", "Q R R", []string{"Q->R", "R->R", "phase", "reset", "stopped"}, []string{}, nil},
		{"other server", "Q R R*", []string{"Q->R", "R->R", "stopped@B"}, []string{"Stop"}, nil},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { // S7
			calls, hook, id := run(t, tc.layout, tc.steps, tc.startErr)
			assert.Equal(t, tc.want, flat(calls))
			if tc.startErr != nil {
				assert.True(t, hasLog(hook, logrus.ErrorLevel, id), "error with server_id expected")
			}
		})
	}
}

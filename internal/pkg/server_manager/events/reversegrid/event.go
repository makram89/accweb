// Package reversegrid restarts an ACC server into segments so that races marked as reverse grid start from the
// reversed qualifying grid. A segment that starts with a race gets a short filler Practice in front (ACC needs a
// non-race session); the filler is not a stored session.
package reversegrid

import (
	"strings"
	"sync"

	"github.com/sirupsen/logrus"

	"github.com/assetto-corsa-web/accweb/internal/pkg/event"
	"github.com/assetto-corsa-web/accweb/internal/pkg/instance"
	"github.com/assetto-corsa-web/accweb/internal/pkg/server_manager"
)

// test seams
var (
	stopInstance            = (*instance.Instance).Stop
	startInstance           = (*instance.Instance).Start
	startInstanceWithAccCfg = (*instance.Instance).StartWithAccCfg
)

var (
	sM     *server_manager.Service
	mu     sync.Mutex
	states = map[string]*state{}
)

// action is a start planned for the next instance_stopped. run nil means the stored config.
type action struct {
	run      *instance.AccConfigFiles
	from, to int
	rest     bool
	filler   int // 1 if run starts with a filler session, else 0
}

// state is the reverse grid state of one server.
type state struct {
	segment  bool // a segment accweb started is running
	from, to int  // stored session range of the running list (segment only)
	filler   int  // 1 if the running list starts with a filler Practice that is not a stored session
	rest     bool // the running segment is a rest segment
	index    int  // local index into the running list (filler included), -1 before the first session
	snapshot map[int]event.EventCarState
	raced    bool
	pending  *action
}

func newState() *state {
	return &state{index: -1}
}

// Register subscribes the reverse grid handler to the event system.
func Register(sm *server_manager.Service) {
	sM = sm
	event.Register(handleEvent)
}

func handleEvent(data event.Eventer) {
	switch ev := data.(type) {
	case event.EventInstanceLive:
		switch dt := ev.Data.(type) {
		case event.EventInstanceLiveSessionChanged:
			onSessionChanged(ev.InstanceId, dt)
		case event.EventInstanceLiveSessionPhaseChanged:
			if strings.HasPrefix(dt.Session, "Race") && dt.Phase == "session" {
				withState(ev.InstanceId, func(_ *instance.Instance, st *state) {
					if st.segment {
						st.raced = true
					}
				})
			}
		case event.EventInstanceLiveResetingRaceWeekend:
			onReset(ev.InstanceId)
		}
	case event.EventInstanceStopped:
		onStopped(ev.InstanceId)
	}
}

// withState runs fn with the server and its state under the lock. It does nothing for servers without marks
// and no running reverse grid flow.
func withState(id string, fn func(i *instance.Instance, st *state)) {
	i, err := sM.GetServerByID(id)
	if err != nil {
		return
	}

	mu.Lock()
	defer mu.Unlock()

	st, ok := states[id]
	if !ok {
		if len(i.Cfg.Settings.ReverseGridSessions) == 0 {
			return
		}
		st = newState()
		states[id] = st
	}

	fn(i, st)
}

func onSessionChanged(id string, dt event.EventInstanceLiveSessionChanged) {
	withState(id, func(i *instance.Instance, st *state) {
		if strings.HasPrefix(dt.OldSession, "Qualifying") {
			st.snapshot = dt.Live
		}

		sessions := i.AccCfg.Event.Sessions
		from, to := 0, len(sessions)
		if st.segment {
			from, to = st.from, st.to
		}
		running := sessions[from:to]
		if st.filler > 0 {
			running = append([]instance.SessionSettings{{SessionType: "P"}}, running...)
		}
		st.index = advanceSession(running, st.index, dt.Session)

		// k is the stored index; it is below from for the filler. The first stored session of the running list
		// (k == from) is the one accweb started it for, so it never starts another restart.
		k := from + st.index - st.filler
		if k <= from || st.pending != nil || !isMarked(i, k) {
			return
		}

		l := logrus.WithField("server_id", id).WithField("session", k)
		if st.snapshot == nil {
			l.Warn("reverse grid race without qualifying snapshot, race runs with the normal grid")
			return
		}

		grid, changed := instance.ReverseGrid(instance.QualifyingGrid(st.snapshot))
		if !changed {
			l.Info("reverse grid equals the normal grid, no restart")
			return
		}

		run := instance.SegmentAccCfg(i.AccCfg, k, k+1, grid)
		st.pending = &action{run: &run, from: k, to: k + 1, filler: fillerOf(run, k, k+1)}
		l.Info("restarting server for reverse grid race")
		goStop(i)
	})
}

func onReset(id string) {
	withState(id, func(i *instance.Instance, st *state) {
		if !st.segment || !st.raced || st.pending != nil {
			st.index = -1
			return
		}

		st.pending = nextSegment(i, st)
		goStop(i)
	})
}

func onStopped(id string) {
	withState(id, func(i *instance.Instance, st *state) {
		p := st.pending
		if p == nil {
			// manual stop or crash: the reverse grid flow ends
			delete(states, id)
			return
		}

		if p.run == nil {
			delete(states, id)
		} else {
			st.segment, st.from, st.to, st.rest, st.filler = true, p.from, p.to, p.rest, p.filler
			st.index, st.raced, st.pending = -1, false, nil
		}

		go func() {
			var err error
			if p.run == nil {
				err = startInstance(i)
			} else {
				err = startInstanceWithAccCfg(i, *p.run)
			}
			if err == nil {
				return
			}

			logrus.WithField("server_id", id).WithError(err).Error("failed to start server for reverse grid race")
			mu.Lock()
			if states[id] == st {
				delete(states, id)
			}
			mu.Unlock()
		}()
	})
}

// nextSegment plans the start after the race of a segment (R9).
func nextSegment(i *instance.Instance, st *state) *action {
	sessions := i.AccCfg.Event.Sessions
	k := st.to
	if st.rest || k >= len(sessions) || st.snapshot == nil {
		return &action{}
	}

	qualifying := instance.QualifyingGrid(st.snapshot)
	if isMarked(i, k) {
		if grid, changed := instance.ReverseGrid(qualifying); changed {
			run := instance.SegmentAccCfg(i.AccCfg, k, k+1, grid)
			return &action{run: &run, from: k, to: k + 1, filler: fillerOf(run, k, k+1)}
		}
	}

	run := instance.SegmentAccCfg(i.AccCfg, k, len(sessions), qualifying)
	return &action{run: &run, from: k, to: len(sessions), rest: true, filler: fillerOf(run, k, len(sessions))}
}

// fillerOf returns how many sessions SegmentAccCfg added in front of the stored sessions [from:to].
func fillerOf(run instance.AccConfigFiles, from, to int) int {
	return len(run.Event.Sessions) - (to - from)
}

func isMarked(i *instance.Instance, k int) bool {
	for _, m := range i.Cfg.Settings.ReverseGridSessions {
		if m == k {
			return true
		}
	}
	return false
}

// advanceSession returns the index of the first session after cur whose type matches the session name, or
// cur if there is none.
func advanceSession(sessions []instance.SessionSettings, cur int, name string) int {
	t := sessionType(name)
	if t == "" {
		return cur
	}

	for k := cur + 1; k < len(sessions); k++ {
		if sessions[k].SessionType == t {
			return k
		}
	}

	return cur
}

func sessionType(name string) string {
	switch {
	case strings.HasPrefix(name, "Practice"):
		return "P"
	case strings.HasPrefix(name, "Qualifying"):
		return "Q"
	case strings.HasPrefix(name, "Race"):
		return "R"
	}
	return ""
}

func goStop(i *instance.Instance) {
	go func() {
		if err := stopInstance(i); err != nil {
			logrus.WithField("server_id", i.GetID()).WithError(err).Error("failed to stop server for reverse grid race")
		}
	}()
}

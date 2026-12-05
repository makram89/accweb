package instance

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/assetto-corsa-web/accweb/internal/pkg/helper"
)

var storedAccFiles = []string{
	configurationJsonName, settingsJsonName, eventJsonName, eventRulesJsonName,
	entrylistJsonName, bopJsonName, assistRulesJsonName,
}

// newServerDir writes the stored files of a server into a fresh temp dir and returns an Instance for it.
// withExe adds a dummy accServer.exe. PATH is emptied so a start can never launch a process (neither the
// binary nor wine): the start preparation still runs and the start itself fails.
func newServerDir(t *testing.T, ac AccConfigFiles, marks []int, withExe bool) *Instance {
	t.Helper()
	t.Setenv("PATH", t.TempDir())

	dir := t.TempDir()
	cfg := AccWebConfigJson{ID: filepath.Base(dir), Settings: AccWebSettingsJson{ReverseGridSessions: marks}}
	require.NoError(t, helper.SaveToPath(dir, accwebConfigJsonName, cfg))
	for name, obj := range map[string]interface{}{
		configurationJsonName: ac.Configuration, settingsJsonName: ac.Settings, eventJsonName: ac.Event,
		eventRulesJsonName: ac.EventRules, entrylistJsonName: ac.Entrylist, bopJsonName: ac.Bop,
		assistRulesJsonName: ac.AssistRules,
	} {
		require.NoError(t, helper.SaveToPath(dir, name, obj))
	}
	if withExe {
		require.NoError(t, os.WriteFile(filepath.Join(dir, accDedicatedServerFile), []byte("dummy"), 0755))
	}

	return &Instance{Path: dir, Cfg: cfg, AccCfg: ac, Live: NewLiveState()}
}

func readStored(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	m := map[string][]byte{}
	for _, name := range append([]string{accwebConfigJsonName}, storedAccFiles...) {
		b, err := os.ReadFile(filepath.Join(dir, name))
		require.NoError(t, err)
		m[name] = b
	}
	return m
}

func readFile(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	require.NoError(t, err)
	return b
}

// S4: Start writes the runtime files, never the stored files
func TestS4_StartWritesRuntimeFilesOnly(t *testing.T) {
	ac := baseCfg("Q R R", entry(1, "S1"), entry(2, "S2"))
	run := SegmentAccCfg(baseCfg("Q R R", entry(1, "S1"), entry(2, "S2")), 2, 3,
		[]GridCar{gc(2, true, "S2"), gc(1, true, "S1")})
	require.NotEqual(t, ac.Event, run.Event, "needs SegmentAccCfg to produce a different config")

	t.Run("normal start", func(t *testing.T) { // S4
		s := newServerDir(t, ac, nil, true)
		before := readStored(t, s.Path)
		_ = s.Start()
		for _, name := range storedAccFiles {
			assert.Equal(t, before[name], readFile(t, filepath.Join(s.Path, "cfg", name)), name)
		}
		assert.Equal(t, before, readStored(t, s.Path))
	})

	t.Run("segment start", func(t *testing.T) { // S4
		s := newServerDir(t, ac, nil, true)
		before := readStored(t, s.Path)
		_ = s.StartWithAccCfg(run)

		var ev EventJson
		var el EntrylistJson
		require.NoError(t, helper.LoadFromPath(filepath.Join(s.Path, "cfg"), eventJsonName, &ev))
		require.NoError(t, helper.LoadFromPath(filepath.Join(s.Path, "cfg"), entrylistJsonName, &el))
		assert.Equal(t, run.Event, ev)
		assert.Equal(t, run.Entrylist, el)
		for _, name := range storedAccFiles {
			if name == eventJsonName || name == entrylistJsonName {
				continue
			}
			assert.Equal(t, before[name], readFile(t, filepath.Join(s.Path, "cfg", name)), name)
		}
		assert.Equal(t, before, readStored(t, s.Path))
	})

	t.Run("entrylist for global lists", func(t *testing.T) { // S4
		s := newServerDir(t, ac, nil, true)
		_ = s.StartWithAccCfg(run)
		assert.Equal(t, run, s.RunAccCfg())
	})

	t.Run("back to normal", func(t *testing.T) { // S4
		s := newServerDir(t, ac, nil, true)
		_ = s.StartWithAccCfg(run)
		_ = s.Start()
		assert.Equal(t, ac, s.RunAccCfg())
	})

	t.Run("start fails", func(t *testing.T) { // S4
		s := newServerDir(t, ac, nil, false)
		before := readStored(t, s.Path)
		assert.Error(t, s.StartWithAccCfg(run))
		assert.Equal(t, before, readStored(t, s.Path))
	})
}

// S10: saving rejects RG marks without a qualifying before them
func TestS10_CanSaveSettingsReverseGrid(t *testing.T) {
	tests := []struct {
		name   string
		layout string
		marks  []int
		ok     bool
	}{
		{"standard", "Q R R", []int{2}, true},
		{"right after qualifying", "Q R", []int{1}, true},
		{"two RG races", "Q R R R R", []int{2, 4}, true},
		{"qualifying earlier, not directly before", "P Q R P R", []int{4}, true},
		{"duplicate index", "Q R R", []int{2, 2}, true},
		{"no marks absent", "Q R", nil, true},
		{"no marks empty", "Q R", []int{}, true},
		{"no qualifying before", "R Q R", []int{0}, false},
		{"practice only before", "P R", []int{1}, false},
		{"mark on a non-race session", "Q R", []int{0}, false},
		{"index out of range", "Q R", []int{2}, false},
		{"index negative", "Q R", []int{-1}, false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { // S10
			ac := baseCfg(tc.layout)
			s := newServerDir(t, ac, nil, false)
			aw := AccWebSettingsJson{ReverseGridSessions: tc.marks}

			err := s.CanSaveSettings(aw, ac)
			if tc.ok {
				assert.NoError(t, err)
				return
			}
			assert.ErrorIs(t, err, ErrInvalidReverseGridSession)

			before := readStored(t, s.Path)
			s.Cfg.Settings.ReverseGridSessions = tc.marks
			s.AccCfg = ac
			assert.ErrorIs(t, s.Save(), ErrInvalidReverseGridSession)
			assert.Equal(t, before, readStored(t, s.Path))
		})
	}
}

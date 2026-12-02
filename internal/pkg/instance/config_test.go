package instance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/assetto-corsa-web/accweb/internal/pkg/helper"
)

const markKey = "reverseGridSessions"

// writeRawAccweb replaces accwebConfig.json with a hand-written plain JSON settings fixture.
func writeRawAccweb(t *testing.T, dir, settings string) []byte {
	t.Helper()
	raw := []byte(`{"id":"` + filepath.Base(dir) + `","md5Sum":"","autoStart":false,"settings":` + settings +
		`,"createdAt":"2026-01-01T00:00:00Z","updatedAt":"2026-01-01T00:00:00Z"}`)
	require.NoError(t, os.WriteFile(filepath.Join(dir, accwebConfigJsonName), raw, 0644))
	return raw
}

func settingsMap(t *testing.T, dir string) map[string]interface{} {
	t.Helper()
	var m map[string]interface{}
	require.NoError(t, helper.LoadFromPath(dir, accwebConfigJsonName, &m))
	return m["settings"].(map[string]interface{})
}

func decoded(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := helper.DecodeBytes(readFile(t, filepath.Join(dir, name)))
	require.NoError(t, err)
	return string(b)
}

const baseSettings = `"autoStart":true,"enableAdvWindowsCfg":false,"advWindowsCfg":null,"enableGlobalEntrylist":true,"enableGlobalBanlist":false`

func loaded(t *testing.T, layout, settings string) (*Instance, []byte) {
	t.Helper()
	s := newServerDir(t, baseCfg(layout), nil, true)
	raw := writeRawAccweb(t, s.Path, settings)
	li, err := LoadServerFromPath(s.Path)
	require.NoError(t, err)
	return li, raw
}

// S5: mark persistence and backward compatibility
func TestS5_MarkPersistence(t *testing.T) {
	t.Run("existing server", func(t *testing.T) { // S5
		s, raw := loaded(t, "Q R R", `{`+baseSettings+`}`)
		assert.Empty(t, s.Cfg.Settings.ReverseGridSessions)
		assert.Equal(t, raw, readFile(t, filepath.Join(s.Path, accwebConfigJsonName)))
	})

	t.Run("existing server saved", func(t *testing.T) { // S5
		s, _ := loaded(t, "Q R R", `{`+baseSettings+`}`)
		accBefore := readStored(t, s.Path)
		delete(accBefore, accwebConfigJsonName)
		require.NoError(t, s.Save())

		st := settingsMap(t, s.Path)
		assert.NotContains(t, st, markKey)
		assert.Subset(t, st, map[string]interface{}{
			"autoStart": true, "enableAdvWindowsCfg": false, "enableGlobalEntrylist": true, "enableGlobalBanlist": false,
		})
		after := readStored(t, s.Path)
		delete(after, accwebConfigJsonName)
		assert.Equal(t, accBefore, after)
	})

	t.Run("marked", func(t *testing.T) { // S5
		s, _ := loaded(t, "Q R R R R", `{`+baseSettings+`,"reverseGridSessions":[2,4]}`)
		assert.Equal(t, []int{2, 4}, s.Cfg.Settings.ReverseGridSessions)
		require.NoError(t, s.Save())
		assert.Equal(t, 1, strings.Count(decoded(t, s.Path, accwebConfigJsonName), markKey))
		again, err := LoadServerFromPath(s.Path)
		require.NoError(t, err)
		assert.Equal(t, []int{2, 4}, again.Cfg.Settings.ReverseGridSessions)
	})

	t.Run("empty list", func(t *testing.T) { // S5
		s, _ := loaded(t, "Q R R", `{`+baseSettings+`,"reverseGridSessions":[]}`)
		require.NoError(t, s.Save())
		assert.NotContains(t, settingsMap(t, s.Path), markKey)
	})

	t.Run("null value", func(t *testing.T) { // S5
		s, _ := loaded(t, "Q R R", `{`+baseSettings+`,"reverseGridSessions":null}`)
		assert.Empty(t, s.Cfg.Settings.ReverseGridSessions)
	})

	t.Run("saved twice", func(t *testing.T) { // S5
		s, _ := loaded(t, "Q R R", `{`+baseSettings+`,"reverseGridSessions":[2]}`)
		require.NoError(t, s.Save())
		first := readStored(t, s.Path)
		require.NoError(t, s.Save())
		assert.Equal(t, first, readStored(t, s.Path))
	})

	t.Run("ACC never sees it", func(t *testing.T) { // S5
		s, _ := loaded(t, "Q R R", `{`+baseSettings+`,"reverseGridSessions":[2]}`)
		require.NoError(t, s.Save())
		_ = s.Start() // fails (no runnable binary) after the runtime files are written

		for _, name := range storedAccFiles {
			assert.NotContains(t, decoded(t, s.Path, name), markKey, name)
			assert.NotContains(t, decoded(t, filepath.Join(s.Path, "cfg"), name), markKey, "cfg/"+name)
		}
	})
}

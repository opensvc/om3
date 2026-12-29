package instance

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A status file of this level loads with its resources, one written at
// level 1, naming them "resources", fails as of another format, so it is
// evaluated again instead of read holding no resource.
func TestLoadStatusFile(t *testing.T) {
	dir := t.TempDir()

	p := filepath.Join(dir, "status.json")
	require.NoError(t, os.WriteFile(p, []byte(`{"avail":"up","resource":{"fs#1":{"status":"up"}}}`), 0o600))
	data, err := LoadStatusFile(p)
	require.NoError(t, err)
	assert.Contains(t, data.Resources, "fs#1")

	old := filepath.Join(dir, "old.json")
	require.NoError(t, os.WriteFile(old, []byte(`{"avail":"up","resources":{"fs#1":{"status":"up"}}}`), 0o600))
	_, err = LoadStatusFile(old)
	assert.ErrorIs(t, err, ErrStatusFileFormat)

	level2 := filepath.Join(dir, "level2.json")
	require.NoError(t, os.WriteFile(level2, []byte(`{"avail":"up","resource":{"fs#1":{"status":"stdby up"}}}`), 0o600))
	_, err = LoadStatusFile(level2)
	assert.ErrorIs(t, err, ErrStatusFileFormat)
	data, err = LoadOldStatusFile(level2)
	require.NoError(t, err)
	assert.Contains(t, data.Resources, "fs#1")

	_, err = LoadStatusFile(filepath.Join(dir, "missing.json"))
	assert.ErrorIs(t, err, os.ErrNotExist)

	bad := filepath.Join(dir, "bad.json")
	require.NoError(t, os.WriteFile(bad, []byte(`not json`), 0o600))
	_, err = LoadStatusFile(bad)
	assert.Error(t, err)
}

// A status file of level 1 is read with its resources by the reader of that
// level, the other keys by the names of this level.
func TestLoadOldStatusFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "status.json")
	require.NoError(t, os.WriteFile(p, []byte(`{"avail":"up","resources":{"ip#1":{"status":"up","info":{"ipaddr":"10.0.0.5"}}}}`), 0o600))
	data, err := LoadOldStatusFile(p)
	require.NoError(t, err)
	assert.Equal(t, "up", data.Avail.String())
	require.Contains(t, data.Resources, "ip#1")
	assert.Equal(t, "10.0.0.5", data.Resources["ip#1"].Info["ipaddr"])

	_, err = LoadOldStatusFile(filepath.Join(t.TempDir(), "missing.json"))
	assert.ErrorIs(t, err, os.ErrNotExist)
}

package nodesinfo

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/rawconfig"
)

// A cache saying null, as one saved from no nodes info, loads as an empty
// map, one the caller can write to: the daemon start panicked on it.
func TestANullCacheLoadsAnEmptyMap(t *testing.T) {
	saved := rawconfig.Paths.Var
	rawconfig.Paths.Var = t.TempDir()
	t.Cleanup(func() { rawconfig.Paths.Var = saved })
	require.NoError(t, os.WriteFile(cacheFile(), []byte("null\n"), 0o644))

	data, err := Load()
	require.NoError(t, err)
	require.NotNil(t, data)
	assert.NotPanics(t, func() { data["node1"] = T{} })
}

// A nil map is saved as an empty cache, not as null.
func TestANilMapIsSavedAsAnEmptyCache(t *testing.T) {
	saved := rawconfig.Paths.Var
	rawconfig.Paths.Var = t.TempDir()
	t.Cleanup(func() { rawconfig.Paths.Var = saved })

	require.NoError(t, Save(nil))
	b, err := os.ReadFile(cacheFile())
	require.NoError(t, err)
	assert.Equal(t, "{}\n", string(b))
}

package agentinfo

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

// Local says the agent running here, under the keys the hb messages and the
// cluster data carry: a peer reads them before it decides to apply the rest
// of a message, so they never change.
func TestLocal(t *testing.T) {
	v := Local()
	require.Equal(t, ConfigCompat, v.ConfigCompat)
	require.Equal(t, DataCompat, v.DataCompat)
	require.NotEmpty(t, v.API, "the api version, read from the embedded spec")
	require.Equal(t, Version(), v.Version)

	b, err := json.Marshal(v)
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, json.Unmarshal(b, &m))
	require.ElementsMatch(t, []string{"version", "api", "config_compat", "data_compat"}, keys(m))
}

func keys(m map[string]any) []string {
	l := make([]string, 0, len(m))
	for k := range m {
		l = append(l, k)
	}
	return l
}

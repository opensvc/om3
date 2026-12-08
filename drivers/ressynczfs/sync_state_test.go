package ressynczfs

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A sync state says its peers "peer". One saved before, saying them
// "peers", is read with its peers, and saved again under the new name:
// an upgrade forgets no peer, which would take a full send.
func TestDecodeSyncStateReadsTheOldName(t *testing.T) {
	state, err := decodeSyncState([]byte(`{"last_snap_guid":"x","peers":{"n2":{"base_guid":"b1"}}}`))
	require.NoError(t, err)
	assert.Equal(t, "x", state.LastSnapGUID)
	require.Contains(t, state.Peers, "n2")
	assert.Equal(t, "b1", state.Peers["n2"].BaseGUID)

	b, err := json.Marshal(state)
	require.NoError(t, err)
	assert.Contains(t, string(b), `"peer":{"n2":`)
	assert.NotContains(t, string(b), `"peers"`)

	state, err = decodeSyncState(b)
	require.NoError(t, err)
	assert.Contains(t, state.Peers, "n2")

	state, err = decodeSyncState([]byte(`{}`))
	require.NoError(t, err)
	assert.NotNil(t, state.Peers)

	_, err = decodeSyncState([]byte(`not json`))
	assert.Error(t, err)
}

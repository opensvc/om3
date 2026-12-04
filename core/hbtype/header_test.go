package hbtype

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A message no longer carries the "monitor" key, which held an empty node
// monitor no node read, and a message of an older version still carrying
// it decodes, the key ignored.
func TestTheMonitorKeyIsGone(t *testing.T) {
	b, err := json.Marshal(Msg{Kind: "ping", Compat: 2, Nodename: "n1"})
	require.NoError(t, err)
	var keys map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(b, &keys))
	_, ok := keys["monitor"]
	assert.False(t, ok, "the monitor key is marshalled")

	old := `{"kind":"ping","compat":1,"gen":{"n2":3},"updated_at":"2026-12-04T10:00:00Z",` +
		`"monitor":{"state":"init","global_expect":"none","local_expect":"none"},` +
		`"node_data":{},"nodename":"n2"}`
	var msg Msg
	require.NoError(t, json.Unmarshal([]byte(old), &msg))
	assert.Equal(t, "n2", msg.Nodename)
	assert.Equal(t, uint64(1), msg.Compat)
	assert.Equal(t, uint64(3), msg.Gen["n2"])
}

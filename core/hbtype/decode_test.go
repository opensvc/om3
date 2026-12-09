package hbtype

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/agentinfo"
	"github.com/opensvc/om3/v3/core/event"
	"github.com/opensvc/om3/v3/core/node"
)

// A message decodes as it was marshalled, its header and its body, and says
// the data format level of its sender.
func TestDecodeReadsWhatWasMarshalled(t *testing.T) {
	in := Msg{
		Kind:       "full",
		DataCompat: agentinfo.DataCompat,
		Agent:      agentinfo.Local(),
		Gen:        node.Gen{"n1": 4, "n2": 7},
		UpdatedAt:  time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC),
		Nodename:   "n1",
		RunID:      "run1",
		Events: map[string][]event.Event{
			"4": {{Kind: "NodeMonitorUpdated", ID: 1, Data: json.RawMessage(`{"node":"n1"}`)}},
		},
		NodeData: node.Node{Monitor: node.Monitor{State: node.MonitorStateIdle}},
	}
	b, err := json.Marshal(in)
	require.NoError(t, err)

	out, err := Decode(b)
	require.NoError(t, err)
	assert.Equal(t, in.Kind, out.Kind)
	assert.Equal(t, agentinfo.Local(), out.Agent)
	assert.Equal(t, agentinfo.DataCompat, out.DataCompat)
	assert.Equal(t, in.Gen, out.Gen)
	assert.True(t, in.UpdatedAt.Equal(out.UpdatedAt))
	assert.Equal(t, in.Nodename, out.Nodename)
	assert.Equal(t, in.RunID, out.RunID)
	require.Len(t, out.Events["4"], 1)
	assert.Equal(t, "NodeMonitorUpdated", out.Events["4"][0].Kind)
	assert.JSONEq(t, `{"node":"n1"}`, string(out.Events["4"][0].Data))
	assert.Equal(t, node.MonitorStateIdle, out.NodeData.Monitor.State)
}

// A message of an agent before the data format level says none: it is of
// level 1. A ping, with no body, decodes as well.
func TestDecodeAMessageWithoutDataCompat(t *testing.T) {
	out, err := Decode([]byte(`{"kind":"ping","compat":1,"gen":{"n2":3},"updated_at":"2026-12-04T10:00:00Z","nodename":"n2"}`))
	require.NoError(t, err)
	assert.Equal(t, uint64(1), out.DataCompat)
	assert.Equal(t, "ping", out.Kind)
	assert.Nil(t, out.Events)
	assert.Equal(t, agentinfo.T{DataCompat: 1}, out.Agent, "the agent is known of its level only")
}

// The header says the agent of the sender, read whatever its level, its
// data level being the one of the message.
func TestTheAgentIsReadWhateverTheLevel(t *testing.T) {
	b := []byte(`{"kind":"ping","data_compat":3,"agent":{"version":"3.1.0","api":"6.0.0","config_compat":4,"data_compat":3,"later":"a field added"},"nodename":"n2"}`)
	out, err := decode(b, 2)
	require.NoError(t, err)
	assert.True(t, out.BodyIgnored)
	assert.Equal(t, agentinfo.T{Version: "3.1.0", API: "6.0.0", ConfigCompat: 4, DataCompat: 3}, out.Agent)

	// The data level of the message is the reference.
	out, err = decode([]byte(`{"kind":"ping","data_compat":2,"agent":{"version":"3.1.0","data_compat":5},"nodename":"n2"}`), 2)
	require.NoError(t, err)
	assert.Equal(t, uint64(2), out.Agent.DataCompat)
}

// A message keeps the keys of its header an agent of level 1 reads: the
// data_compat it decides on, and no compat of another type than the integer
// it decodes, which would fail the whole message.
func TestTheHeaderStaysReadableByLevel1(t *testing.T) {
	b, err := json.Marshal(Msg{Kind: "ping", DataCompat: agentinfo.DataCompat, Agent: agentinfo.Local(), Nodename: "n1"})
	require.NoError(t, err)
	var level1 struct {
		Kind       string `json:"kind"`
		Compat     uint64 `json:"compat"`
		DataCompat uint64 `json:"data_compat"`
		Nodename   string `json:"nodename"`
	}
	require.NoError(t, json.Unmarshal(b, &level1))
	assert.Equal(t, agentinfo.DataCompat, level1.DataCompat)
	assert.Equal(t, "n1", level1.Nodename)
}

// A header that does not decode, or a body, fails the message, which the
// driver logs and drops, as it did.
func TestDecodeErrors(t *testing.T) {
	_, err := Decode([]byte(`{"kind":"ping","gen":"not a gen","nodename":"n2"}`))
	assert.ErrorContains(t, err, "header")

	_, err = Decode([]byte(`not json`))
	assert.ErrorContains(t, err, "header")

	// A body is decoded at the level of this node only: the messages say it.
	level := fmt.Sprintf(`"data_compat":%d`, agentinfo.DataCompat)
	msg, err := Decode([]byte(`{"kind":"full","nodename":"n2",` + level + `,"node_data":{"monitor":"not a monitor"}}`))
	assert.ErrorContains(t, err, "node data")
	assert.Equal(t, "n2", msg.Nodename, "the header decoded")

	_, err = Decode([]byte(`{"kind":"patch","nodename":"n2",` + level + `,"event":["not events"]}`))
	assert.ErrorContains(t, err, "events")
}

// The body of a message of another data format level is not decoded: its
// header says who sent it, at which level, and that its body is ignored, a
// body this agent could not read failing it no more.
func TestTheBodyOfAnotherDataLevelIsIgnored(t *testing.T) {
	b := []byte(`{"kind":"full","compat":2,"data_compat":3,"gen":{"n2":5},"updated_at":"2026-12-04T10:00:00Z","nodename":"n2","run_id":"run2","node_data":{"monitor":{"state":42}},"event":"not events"}`)
	out, err := decode(b, 2)
	require.NoError(t, err, "the body is not read")
	assert.True(t, out.BodyIgnored)
	assert.Equal(t, uint64(3), out.DataCompat)
	assert.Equal(t, "full", out.Kind)
	assert.Equal(t, "n2", out.Nodename)
	assert.Equal(t, "run2", out.RunID)
	assert.Equal(t, node.Gen{"n2": 5}, out.Gen)
	assert.Nil(t, out.Events)
	assert.Equal(t, node.Node{}, out.NodeData)

	// An agent before the level, said 1, is ignored by an agent at 2.
	out, err = decode([]byte(`{"kind":"ping","compat":1,"nodename":"n3"}`), 2)
	require.NoError(t, err)
	assert.True(t, out.BodyIgnored)
	assert.Equal(t, uint64(1), out.DataCompat)

	// At the level of this agent, the body is read.
	out, err = decode([]byte(`{"kind":"ping","compat":1,"data_compat":2,"nodename":"n3"}`), 2)
	require.NoError(t, err)
	assert.False(t, out.BodyIgnored)
}

// The header says the trust of the sender, read whatever its level: the
// nodes agree on one cluster ca whatever their data levels. A sender saying
// none, an agent before it, gives none.
func TestTheTrustIsReadWhateverTheLevel(t *testing.T) {
	b := []byte(`{"kind":"ping","data_compat":3,"nodename":"n2","trust":{"state":"new","ca_fingerprint":"ab","cert_fingerprint":"cd","ca_not_before":"2026-12-09T10:00:00Z"}}`)
	out, err := decode(b, 2)
	require.NoError(t, err)
	assert.True(t, out.BodyIgnored)
	require.NotNil(t, out.Trust)
	assert.Equal(t, node.Trust{
		State:           node.TrustNew,
		CAFingerprint:   "ab",
		CertFingerprint: "cd",
		CANotBefore:     time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC),
	}, *out.Trust)

	out, err = decode([]byte(`{"kind":"ping","data_compat":2,"nodename":"n2"}`), 2)
	require.NoError(t, err)
	assert.Nil(t, out.Trust)
}

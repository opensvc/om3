package daemondata

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/agentinfo"
	"github.com/opensvc/om3/v3/core/clusterdump"
	"github.com/opensvc/om3/v3/core/hbtype"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/pubsub"
)

var peerCompatT0 = time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)

// newPeerCompatTestData returns the data of n1, whose events of gens 4 and 5
// are queued, and which applied the data of its peer n2 up to its gen 10,
// n2 having applied n1 up to its gen 4.
func newPeerCompatTestData(spy pubsub.Publisher) *data {
	node.InitData()
	return &data{
		localNode:    "n1",
		gen:          5,
		clusterNodes: map[string]struct{}{"n1": {}, "n2": {}},
		hbGens: map[string]node.Gen{
			"n1": {"n1": 5, "n2": 10},
			"n2": {"n1": 4, "n2": 10},
		},
		hbMessageType:      "patch",
		hbMsgType:          map[string]string{"n1": "patch", "n2": "patch"},
		hbMsgPatchLength:   map[string]int{},
		hbPatchMsgUpdated:  map[string]time.Time{},
		previousRemoteInfo: map[string]remoteInfo{},
		peerRuns:           map[string]peerRun{"n2": {id: "run1", updatedAt: peerCompatT0}},
		peerRunCandidates:  map[string]peerRunCandidate{},
		peerCompat:         map[string]node.PeerCompat{"n2": {DataCompat: agentinfo.DataCompat}},
		awaitFull:          map[string]struct{}{},
		eventQueue:         eventQueue{"4": nil, "5": nil},
		clusterData: msgbus.NewClusterData(&clusterdump.Data{Cluster: clusterdump.Cluster{
			Node: map[string]node.Node{
				"n1": {Status: node.Status{Gen: node.Gen{"n1": 5, "n2": 10}}},
				"n2": {Config: node.Config{Env: "applied"}, Status: node.Status{Gen: node.Gen{"n1": 4, "n2": 10}}},
			},
		}}),
		log:       plog.NewDefaultLogger(),
		publisher: spy,
	}
}

func peerCompatMsg(kind string, gen uint64, at time.Duration) *hbtype.Msg {
	return &hbtype.Msg{
		Kind:       kind,
		DataCompat: agentinfo.DataCompat,
		Nodename:   "n2",
		RunID:      "run1",
		UpdatedAt:  peerCompatT0.Add(at),
		Gen:        node.Gen{"n2": gen, "n1": 4},
	}
}

func ignoredMsg(kind string, at time.Duration) *hbtype.Msg {
	msg := peerCompatMsg(kind, 12, at)
	msg.DataCompat = agentinfo.DataCompat + 1
	msg.BodyIgnored = true
	return msg
}

func peerCompatPublished(spy *tombstonePubSpy) []node.PeerCompat {
	var l []node.PeerCompat
	for _, m := range spy.msgs {
		if c, ok := m.(*msgbus.HeartbeatPeerCompatUpdated); ok {
			l = append(l, c.Value)
		}
	}
	return l
}

// A peer of another data format level is ignored: the data applied of it is
// kept, the gens exchanged with it are forgotten, so that neither node asks
// the other a full message and the events of this node are not kept for it,
// and it is not a joined node. It is published once.
func TestAPeerOfAnotherDataLevelIsIgnored(t *testing.T) {
	spy := &tombstonePubSpy{}
	d := newPeerCompatTestData(spy)

	d.onReceiveHbMsg(ignoredMsg("patch", time.Second))
	d.onReceiveHbMsg(ignoredMsg("full", 2*time.Second))

	assert.Equal(t, "applied", d.clusterData.Cluster.Node["n2"].Config.Env, "the data applied is kept")
	assert.NotContains(t, d.hbGens, "n2")
	assert.NotContains(t, d.hbGens["n1"], "n2")
	assert.NotContains(t, d.clusterData.Cluster.Node["n1"].Status.Gen, "n2")
	assert.False(t, d.isPeerDataApplied("n2"))
	ignored := node.PeerCompat{DataCompat: agentinfo.DataCompat + 1, IsIgnored: true}
	assert.Equal(t, []node.PeerCompat{ignored}, peerCompatPublished(spy), "published once")
	require.NotNil(t, node.CompatData.GetByNode("n2"))
	assert.Equal(t, ignored, *node.CompatData.GetByNode("n2"))

	d.setNextMsgType()
	assert.Equal(t, "ping", d.hbMessageType, "no peer applies the data of this node")
	d.purgeAppliedPatchQueue()
	assert.Empty(t, d.eventQueue, "no event kept for the peer ignored")
}

// The events of this node are kept for the peers applying them only: a peer
// ignored does not hold them back.
func TestAPeerIgnoredDoesNotHoldTheEventQueue(t *testing.T) {
	d := newPeerCompatTestData(&tombstonePubSpy{})
	d.clusterNodes["n3"] = struct{}{}
	d.hbGens["n3"] = node.Gen{"n1": 5, "n3": 1}
	d.hbGens["n1"]["n3"] = 1

	d.onReceiveHbMsg(ignoredMsg("ping", time.Second))
	d.purgeAppliedPatchQueue()
	assert.Empty(t, d.eventQueue, "n3 applied gen 5, n2 at gen 4 is ignored")
	d.setNextMsgType()
	assert.Equal(t, "patch", d.hbMessageType, "n3 applies the patches")
}

// A peer ignored back at the level of this node is asked its full data: its
// patches are not applied, its full data is, and it is told applied again
// after the events of that data.
func TestAPeerIgnoredBackAtTheLevelIsAskedItsFullData(t *testing.T) {
	spy := &tombstonePubSpy{}
	d := newPeerCompatTestData(spy)
	d.onReceiveHbMsg(ignoredMsg("patch", time.Second))
	spy.msgs = nil

	d.onReceiveHbMsg(peerCompatMsg("patch", 13, 2*time.Second))
	assert.Equal(t, uint64(0), d.hbGens["n1"]["n2"], "the full data is asked")
	assert.Equal(t, "applied", d.clusterData.Cluster.Node["n2"].Config.Env, "the patch is not applied")
	assert.False(t, d.isPeerDataApplied("n2"))
	assert.Empty(t, peerCompatPublished(spy))

	full := peerCompatMsg("full", 14, 3*time.Second)
	full.NodeData = node.Node{Agent: agentinfo.T{Version: "new"}, Config: node.Config{Env: "new"}, Status: node.Status{Gen: node.Gen{"n2": 14, "n1": 0}}}
	d.onReceiveHbMsg(full)
	assert.Equal(t, "new", d.clusterData.Cluster.Node["n2"].Config.Env, "the full data is applied")
	require.NotNil(t, node.AgentData.GetByNode("n2"))
	assert.Equal(t, "new", node.AgentData.GetByNode("n2").Version, "the api serves the agent applied")
	assert.Equal(t, uint64(14), d.hbGens["n1"]["n2"])
	assert.True(t, d.isPeerDataApplied("n2"))
	assert.Equal(t, []node.PeerCompat{{DataCompat: agentinfo.DataCompat}}, peerCompatPublished(spy))
	dataAt, compatAt := -1, -1
	for i, m := range spy.msgs {
		switch m.(type) {
		case *msgbus.NodeDataUpdated:
			dataAt = i
		case *msgbus.HeartbeatPeerCompatUpdated:
			compatAt = i
		}
	}
	require.NotEqual(t, -1, dataAt)
	assert.Less(t, dataAt, compatAt, "told applied again after the data")
}

// The level of a peer of the same level is published on its first message,
// then on a change only.
func TestThePeerDataLevelIsPublishedOnChange(t *testing.T) {
	spy := &tombstonePubSpy{}
	d := newPeerCompatTestData(spy)
	d.peerCompat = map[string]node.PeerCompat{}

	d.onReceiveHbMsg(peerCompatMsg("ping", 10, time.Second))
	d.onReceiveHbMsg(peerCompatMsg("ping", 10, 2*time.Second))
	assert.Equal(t, []node.PeerCompat{{DataCompat: agentinfo.DataCompat}}, peerCompatPublished(spy))
	assert.True(t, d.isPeerDataApplied("n2"))
}

// A peer dropped is forgotten, its level and whether it was ignored.
func TestADroppedPeerLevelIsForgotten(t *testing.T) {
	d := newPeerCompatTestData(&tombstonePubSpy{})
	d.onReceiveHbMsg(ignoredMsg("ping", time.Second))
	require.NotNil(t, node.CompatData.GetByNode("n2"))

	d.forgetPeerCompat("n2")
	assert.NotContains(t, d.peerCompat, "n2")
	assert.NotContains(t, d.awaitFull, "n2")
	assert.Nil(t, node.CompatData.GetByNode("n2"))
}

// The heartbeat status says the data format level of each node, and whether
// the body of its messages is ignored.
func TestTheHbLastMessagesSayTheDataLevels(t *testing.T) {
	d := newPeerCompatTestData(&tombstonePubSpy{})
	d.hbMsgPatchLength = map[string]int{"n1": 0, "n2": 0}
	assert.Equal(t, agentinfo.DataCompat, d.hbLastMessageOf("n1").DataCompat, "the local node")
	assert.Equal(t, agentinfo.DataCompat, d.hbLastMessageOf("n2").DataCompat)
	assert.False(t, d.hbLastMessageOf("n2").IsIgnored)

	d.hbStatusChanged = false
	d.onReceiveHbMsg(ignoredMsg("ping", time.Second))
	assert.True(t, d.hbStatusChanged, "the heartbeat status is published again")
	last := d.hbLastMessageOf("n2")
	assert.Equal(t, agentinfo.DataCompat+1, last.DataCompat)
	assert.True(t, last.IsIgnored)
	assert.Equal(t, "ping", last.Type)

	assert.Equal(t, uint64(0), d.hbLastMessageOf("n3").DataCompat, "a node not heard yet")
}

// A message of another data format level, as the hb drivers decode it, makes
// its sender ignored, the data applied of it kept: the drivers no longer
// read its body.
func TestAMessageDecodedOfAnotherLevelMakesItsSenderIgnored(t *testing.T) {
	d := newPeerCompatTestData(&tombstonePubSpy{})
	in := peerCompatMsg("full", 12, time.Second)
	in.DataCompat = agentinfo.DataCompat + 1
	in.Agent = agentinfo.T{Version: "3.9.0", API: "9.0.0", ConfigCompat: 9, DataCompat: agentinfo.DataCompat + 1}
	in.NodeData = node.Node{Config: node.Config{Env: "of another level"}}
	b, err := json.Marshal(in)
	require.NoError(t, err)

	msg, err := hbtype.Decode(b)
	require.NoError(t, err)
	require.True(t, msg.BodyIgnored)
	d.onReceiveHbMsg(&msg)

	assert.Equal(t, "applied", d.clusterData.Cluster.Node["n2"].Config.Env, "the data applied is kept")
	require.NotNil(t, node.CompatData.GetByNode("n2"))
	assert.True(t, node.CompatData.GetByNode("n2").IsIgnored)

	assert.Equal(t, in.Agent, d.clusterData.Cluster.Node["n2"].Agent, "the agent is read from the header")
	require.NotNil(t, node.AgentData.GetByNode("n2"))
	assert.Equal(t, in.Agent, *node.AgentData.GetByNode("n2"), "the api serves it")
}

// A peer of another data format level is ignored before its message type is
// published: its first message, a patch, does not list it among the joined
// nodes, a node rejoining taking it as rejoined.
func TestAnIgnoredPeerIsNotListedJoined(t *testing.T) {
	spy := &tombstonePubSpy{}
	d := newPeerCompatTestData(spy)
	d.clusterNodes["n3"] = struct{}{}
	msg := peerCompatMsg("patch", 3, time.Second)
	msg.Nodename = "n3"
	msg.RunID = "run3"
	msg.Gen = node.Gen{"n3": 3, "n1": 5}
	msg.DataCompat = agentinfo.DataCompat + 1
	msg.BodyIgnored = true
	d.onReceiveHbMsg(msg)

	var found bool
	for _, m := range spy.msgs {
		if e, ok := m.(*msgbus.HeartbeatMessageTypeUpdated); ok && e.Node == "n3" {
			found = true
			assert.NotContains(t, e.JoinedNodes, "n3")
		}
	}
	require.True(t, found, "the message type of n3 is published")
}

package nmon

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/cluster"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/plog"
)

// A peer heard is a live peer, its data applied or not: the one ignored, for
// being of another data format level, is in the votes and in the speaker
// election, so that a cluster upgraded node by node neither splits nor has
// two speakers.
func TestAPeerHeardInAHbHeaderIsLive(t *testing.T) {
	const nodename = "node2"
	m := &Manager{
		localhost:     nodename,
		log:           plog.NewDefaultLogger(),
		publisher:     &recordingPublisher{},
		livePeers:     map[string]bool{nodename: true},
		clusterConfig: cluster.Config{Nodes: []string{"node1", nodename}},
	}
	t.Cleanup(func() { node.StatusData.Unset(nodename) })
	m.updateSpeakerAndPublish()
	assert.True(t, m.nodeStatus.IsLeader, "alone, node2 speaks")

	m.onHeartbeatPeerCompatUpdated(&msgbus.HeartbeatPeerCompatUpdated{
		Node:  "node1",
		Value: node.PeerCompat{DataCompat: node.DataCompat + 1, IsIgnored: true},
	})
	assert.True(t, m.livePeers["node1"], "node1 ignored is live")
	assert.False(t, m.nodeStatus.IsLeader, "node1 speaks")

	m.onHeartbeatPeerCompatUpdated(&msgbus.HeartbeatPeerCompatUpdated{Node: nodename})
	assert.Len(t, m.livePeers, 2)
}

func ignoreNode2(m *Manager, ignored bool) {
	m.onHeartbeatPeerCompatUpdated(&msgbus.HeartbeatPeerCompatUpdated{
		Node:  "node2",
		Value: node.PeerCompat{DataCompat: node.DataCompat + 1, IsIgnored: ignored},
	})
}

// A node orchestration is refused while a peer is ignored, as the peer would
// not take it: the upgrade, which brings the nodes back to one level, and the
// abort are not.
func TestANodeOrchestrationIsRefusedWithAPeerIgnored(t *testing.T) {
	// The forget of a peer saves the nodes info cache: in a var directory
	// of the test's own, not in the one of the node running the tests.
	savedVar := rawconfig.Paths.Var
	rawconfig.Paths.Var = t.TempDir()
	t.Cleanup(func() { rawconfig.Paths.Var = savedVar })
	pub := &pubRecorder{}
	m := newFreezeTestManager(t, node.MonitorStateIdle, node.MonitorGlobalExpectNone)
	m.publisher = pub
	m.livePeers = map[string]bool{"node1": true}
	m.nodeMonitor["node1"] = node.Monitor{State: node.MonitorStateIdle}
	ignoreNode2(m, true)

	frozen := node.MonitorGlobalExpectFrozen
	id := uuid.New()
	m.onSetNodeMonitor(&msgbus.SetNodeMonitor{Node: "node1", Value: node.MonitorUpdate{GlobalExpect: &frozen, CandidateOrchestrationID: id}})
	var reason string
	for _, msg := range pub.msgs {
		if r, ok := msg.(*msgbus.NodeOrchestrationRefused); ok && r.ID == id.String() {
			reason = r.Reason
		}
	}
	assert.Contains(t, reason, "nodes node2 run another data format level")
	assert.Equal(t, node.MonitorGlobalExpectNone, m.state.GlobalExpect)

	for _, ge := range []node.MonitorGlobalExpect{node.MonitorGlobalExpectUpgraded, node.MonitorGlobalExpectAborted} {
		assert.NoError(t, m.dataCompatRefusal(ge), ge.String())
	}
	ignoreNode2(m, false)
	assert.NoError(t, m.dataCompatRefusal(frozen), "node2 back")
	ignoreNode2(m, true)
	m.onForgetPeer(&msgbus.ForgetPeer{Node: "node2"})
	assert.NoError(t, m.dataCompatRefusal(frozen), "node2 forgotten")
}

// The hb secret rotation, a join and a leave go to the peers in the data of
// this node: they are refused while a peer ignores it.
func TestASecretRotationIsRefusedWithAPeerIgnored(t *testing.T) {
	pub := &recordingPublisher{}
	m := &Manager{
		localhost:     "node1",
		log:           plog.NewDefaultLogger(),
		publisher:     pub,
		livePeers:     map[string]bool{"node1": true},
		clusterConfig: cluster.Config{Nodes: []string{"node1", "node2"}},
	}
	t.Cleanup(func() { node.StatusData.Unset("node1") })
	ignoreNode2(m, true)

	m.onHeartbeatRotateRequest(&msgbus.HeartbeatRotateRequest{ID: uuid.New()})
	require.NotEmpty(t, pub.messages)
	e, ok := pub.messages[len(pub.messages)-1].(*msgbus.HeartbeatRotateError)
	require.True(t, ok)
	assert.Equal(t, "nodes node2 run another data format level", e.Reason)

	assert.ErrorContains(t, m.clusterConfigChangeRefusal(), "nodes node2 run another data format level")
	ignoreNode2(m, false)
	assert.NoError(t, m.clusterConfigChangeRefusal())
}

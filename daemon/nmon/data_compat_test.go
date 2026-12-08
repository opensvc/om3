package nmon

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/agentinfo"
	"github.com/opensvc/om3/v3/core/cluster"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/daemon/session"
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
		Value: node.PeerCompat{DataCompat: agentinfo.DataCompat + 1, IsIgnored: true},
	})
	assert.True(t, m.livePeers["node1"], "node1 ignored is live")
	assert.False(t, m.nodeStatus.IsLeader, "node1 speaks")

	m.onHeartbeatPeerCompatUpdated(&msgbus.HeartbeatPeerCompatUpdated{Node: nodename})
	assert.Len(t, m.livePeers, 2)
}

func ignoreNode2(m *Manager, ignored bool) {
	m.onHeartbeatPeerCompatUpdated(&msgbus.HeartbeatPeerCompatUpdated{
		Node:  "node2",
		Value: node.PeerCompat{DataCompat: agentinfo.DataCompat + 1, IsIgnored: ignored},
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

func hearNode2At(m *Manager, level uint64) {
	m.onHeartbeatPeerCompatUpdated(&msgbus.HeartbeatPeerCompatUpdated{
		Node:  "node2",
		Value: node.PeerCompat{DataCompat: level, IsIgnored: level != agentinfo.DataCompat},
	})
}

// A node waiting for its turn to upgrade upgrades at once when a peer is
// heard at a higher data format level, one upgraded already: its node
// monitor is frozen, its turn never seen ending, and the nodes exchange no
// data until they all run that level.
func TestAnUpgradeGoesParallelOnAPeerOfAHigherLevel(t *testing.T) {
	saved := cmdPath
	SetCmdPathForTest("/bin/true")
	t.Cleanup(func() { SetCmdPathForTest(saved) })
	publisher := &recordingPublisher{}
	m, id := newUpgradeTestManager(t, publisher)
	m.cmdC = make(chan any, 1)
	m.clusterConfig.Nodes = []string{"node2", "node1"}
	// node2 upgraded first: its last monitor applied says it upgrades.
	m.nodeMonitor["node2"] = node.Monitor{State: node.MonitorStateUpgrade, GlobalExpect: node.MonitorGlobalExpectUpgraded}
	m.orchestrateUpgraded()
	require.Equal(t, "node node2 is upgrade", m.upgradeWaiting)

	m.livePeers = map[string]bool{"node1": true}
	hearNode2At(m, agentinfo.DataCompat+1)
	require.Equal(t, node.MonitorStateUpgrade, m.state.State, "upgrades now")
	require.True(t, m.upgradeFlagIs(id.String()))
	select {
	case c := <-m.cmdC:
		require.Equal(t, cmdOrchestrate{state: node.MonitorStateUpgrade, newState: node.MonitorStateUpgradeSuccess}, c)
	case <-time.After(10 * time.Second):
		t.Fatal("the update pkg did not end")
	}
}

// A peer of a lower data format level does not make the upgrade parallel:
// the node still waits for its turn.
func TestAnUpgradeWaitsItsTurnOnAPeerOfALowerLevel(t *testing.T) {
	publisher := &recordingPublisher{}
	m, _ := newUpgradeTestManager(t, publisher)
	m.clusterConfig.Nodes = []string{"node2", "node1"}
	m.livePeers = map[string]bool{"node1": true}
	hearNode2At(m, agentinfo.DataCompat-1)
	require.Equal(t, node.MonitorStateIdle, m.state.State)
	require.Equal(t, "node node2 upgrades before this one", m.upgradeWaiting)
}

// The parallel upgrade is still given up on a node of the level of this one
// in a failed state.
func TestAParallelUpgradeGivesUpOnAFailedPeer(t *testing.T) {
	publisher := &recordingPublisher{}
	m, _ := newUpgradeTestManager(t, publisher)
	m.clusterConfig.Nodes = []string{"node1", "node2", "node3"}
	m.nodeMonitor["node3"] = node.Monitor{State: node.MonitorStateUpgradeFailure}
	m.livePeers = map[string]bool{"node1": true}
	hearNode2At(m, agentinfo.DataCompat+1)
	require.Equal(t, node.MonitorGlobalExpectNone, m.state.GlobalExpect)
	end := lastEnd(t, publisher)
	require.True(t, end.Failed)
	require.Equal(t, "upgrade failed on node3", end.Error)
}

// An upgrade is refused while a peer of a lower data format level is
// ignored: it ignores the global expect of this node, and would never take
// it. A peer of a higher level does not refuse it.
func TestAnUpgradeIsRefusedWithAPeerOfALowerLevel(t *testing.T) {
	m := newTestManager(&recordingPublisher{})
	m.livePeers = map[string]bool{"node1": true}
	hearNode2At(m, agentinfo.DataCompat-1)
	err := m.dataCompatRefusal(node.MonitorGlobalExpectUpgraded)
	require.ErrorContains(t, err, "nodes node2 run a lower data format level and would not take it: run om node update pkg on them")

	hearNode2At(m, agentinfo.DataCompat+1)
	require.NoError(t, m.dataCompatRefusal(node.MonitorGlobalExpectUpgraded))
}

func endsOf(publisher *recordingPublisher, id string) int {
	n := 0
	for _, m := range publisher.messages {
		if e, ok := m.(*msgbus.NodeOrchestrationEnd); ok && e.ID == id {
			n++
		}
	}
	return n
}

// A daemon restarted by an upgrade registers the orchestration of its flag
// as running from its start: the nodes upgraded to a new level ignore the
// peers still running it, so no node would know it. Its end is told once
// every peer runs the level of this node, and none runs it any more.
func TestTheUpgradeOfTheFlagIsRegisteredAndEnded(t *testing.T) {
	publisher := &recordingPublisher{}
	savedVar := rawconfig.Paths.Var
	rawconfig.Paths.Var = t.TempDir()
	t.Cleanup(func() { rawconfig.Paths.Var = savedVar })
	require.NoError(t, os.MkdirAll(filepath.Join(rawconfig.Paths.Var, "node"), 0o755))
	m := newTestManager(publisher)
	m.clusterConfig.Nodes = []string{"node1", "node2"}
	m.nodeMonitor = map[string]node.Monitor{"node2": {}}
	m.livePeers = map[string]bool{"node1": true}
	id := uuid.New()
	require.NoError(t, m.writeUpgradeFlag(id.String()))

	m.registerUpgradeFromFlag()
	o, ok := session.GetOrchestration(id.String())
	require.True(t, ok, "registered")
	assert.Equal(t, session.StateRunning, o.State)
	assert.Equal(t, "upgraded", o.Expect)

	// node2 not heard yet: down, or its upgrade still running.
	m.settleUpgraded()
	assert.Zero(t, endsOf(publisher, id.String()), "node2 not heard")

	// node2 not upgraded yet.
	hearNode2At(m, agentinfo.DataCompat-1)
	m.settleUpgraded()
	assert.Zero(t, endsOf(publisher, id.String()), "node2 runs another level")

	// node2 upgraded, back at the level, and still running it.
	hearNode2At(m, agentinfo.DataCompat)
	m.nodeMonitor["node2"] = node.Monitor{State: node.MonitorStateUpgrade, OrchestrationID: id}
	m.settleUpgraded()
	assert.Zero(t, endsOf(publisher, id.String()), "node2 runs it")

	m.nodeMonitor["node2"] = node.Monitor{State: node.MonitorStateIdle}
	m.settleUpgraded()
	m.settleUpgraded()
	assert.Equal(t, 1, endsOf(publisher, id.String()), "ended, once")
	assert.FileExists(t, upgradeFlagFile(), "kept, against the orchestration adopted again")
}

// A peer ignored, then forgotten as stale, is not seen upgraded: the
// orchestration of the flag goes on.
func TestTheUpgradeOfTheFlagWaitsForAPeerForgotten(t *testing.T) {
	publisher := &recordingPublisher{}
	savedVar := rawconfig.Paths.Var
	rawconfig.Paths.Var = t.TempDir()
	t.Cleanup(func() { rawconfig.Paths.Var = savedVar })
	require.NoError(t, os.MkdirAll(filepath.Join(rawconfig.Paths.Var, "node"), 0o755))
	m := newTestManager(publisher)
	m.clusterConfig.Nodes = []string{"node1", "node2"}
	m.nodeMonitor = map[string]node.Monitor{"node2": {}}
	m.livePeers = map[string]bool{"node1": true}
	id := uuid.New()
	require.NoError(t, m.writeUpgradeFlag(id.String()))
	m.registerUpgradeFromFlag()

	hearNode2At(m, agentinfo.DataCompat-1)
	// What onForgetPeer forgets of it, without its quorum check.
	delete(m.nodeMonitor, "node2")
	delete(m.livePeers, "node2")
	delete(m.ignoredPeers, "node2")
	delete(m.ignoredPeerLevels, "node2")
	m.settleUpgraded()
	assert.Zero(t, endsOf(publisher, id.String()), "node2 forgotten")
}

// No flag, nothing registered.
func TestNoUpgradeIsRegisteredWithoutFlag(t *testing.T) {
	savedVar := rawconfig.Paths.Var
	rawconfig.Paths.Var = t.TempDir()
	t.Cleanup(func() { rawconfig.Paths.Var = savedVar })
	m := newTestManager(&recordingPublisher{})
	m.registerUpgradeFromFlag()
	assert.Empty(t, m.upgradeFlagEnding)
}

// The orchestration of the flag adopted again from a peer is ended by its
// own end, and not told ended a second time.
func TestTheUpgradeAdoptedAgainIsEndedOnce(t *testing.T) {
	publisher := &recordingPublisher{}
	m, id := newUpgradeTestManager(t, publisher)
	require.NoError(t, m.writeUpgradeFlag(id.String()))
	m.registerUpgradeFromFlag()
	m.orchestrateUpgraded()
	assert.Empty(t, m.upgradeFlagEnding)
	m.settleUpgraded()
	assert.Equal(t, 1, endsOf(publisher, id.String()))
}

// The levels of the peers heard before the subscription started are read
// at start: their publication is not repeated, and a peer ignored missed
// was out of the votes, a node orchestration accepted, and the upgrade of
// the flag ended.
func TestThePeerLevelsAreLoadedAtStart(t *testing.T) {
	node.InitData()
	t.Cleanup(node.InitData)
	node.CompatData.Set("node1", &node.PeerCompat{DataCompat: agentinfo.DataCompat})
	node.CompatData.Set("node2", &node.PeerCompat{DataCompat: agentinfo.DataCompat + 1, IsIgnored: true})

	publisher := &recordingPublisher{}
	m := newTestManager(publisher)
	m.log = plog.NewDefaultLogger()
	m.livePeers = map[string]bool{"node1": true}
	m.nodeMonitor = map[string]node.Monitor{}
	m.upgradeFlagEnding = uuid.New().String()
	m.clusterConfig.Nodes = []string{"node1", "node2"}

	m.loadPeerCompat()
	assert.True(t, m.livePeers["node2"], "node2 votes")
	assert.Len(t, m.livePeers, 2, "the local node is not loaded as a peer")
	assert.ErrorContains(t, m.dataCompatRefusal(node.MonitorGlobalExpectFrozen), "nodes node2 run another data format level")
	m.tellUpgradeEndFromFlag()
	assert.Zero(t, endsOf(publisher, m.upgradeFlagEnding), "node2 runs another level")
}

// A node not in the cluster config at start is not loaded as a peer: removed
// while the daemon started, its level was recorded before daemondata heard of
// the removal, and it would vote until forgotten.
func TestANonMemberLevelIsNotLoadedAtStart(t *testing.T) {
	node.InitData()
	t.Cleanup(node.InitData)
	node.CompatData.Set("node2", &node.PeerCompat{DataCompat: agentinfo.DataCompat + 1, IsIgnored: true})
	node.CompatData.Set("node3", &node.PeerCompat{DataCompat: agentinfo.DataCompat + 1, IsIgnored: true})

	m := newTestManager(&recordingPublisher{})
	m.log = plog.NewDefaultLogger()
	m.livePeers = map[string]bool{"node1": true}
	m.clusterConfig.Nodes = []string{"node1", "node2"}

	m.loadPeerCompat()
	assert.True(t, m.livePeers["node2"], "node2 votes")
	assert.False(t, m.livePeers["node3"], "node3 is not a member")
	assert.False(t, m.ignoredPeers["node3"], "node3 is not a member")
}

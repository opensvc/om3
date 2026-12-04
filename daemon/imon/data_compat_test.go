package imon

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/daemon/msgbus"
)

func ignorePeer(m *Manager, peer string, ignored bool) {
	m.onHeartbeatPeerCompatUpdated(&msgbus.HeartbeatPeerCompatUpdated{
		Node:  peer,
		Value: node.PeerCompat{DataCompat: node.DataCompat + 1, IsIgnored: ignored},
	})
}

// The orchestration of an object is paused while a node of its scope is a
// peer ignored, of another data format level, whether this node holds its
// instance data or not: a node restarted at another level holds none. An
// object out of its scope is not paused, nor once the peer is forgotten or
// no longer ignored.
func TestTheOrchestrationPausesWhileAScopePeerIsIgnored(t *testing.T) {
	m := newTestManager(&pubSpy{})
	m.instConfig.Scope = []string{"node1", "node2"}
	ignorePeer(m, "node2", true)

	reason := m.dataCompatPause()
	assert.Contains(t, reason, "node node2 runs another data format level")
	v, why := m.isHAOrchestrateable()
	assert.False(t, v, "no instance data of node2 is held")
	assert.Equal(t, reason, why)

	m.instConfig.Scope = []string{"node1", "node3"}
	assert.Empty(t, m.dataCompatPause(), "node2 out of the scope")

	m.instConfig.Scope = []string{"node1", "node2"}
	ignorePeer(m, "node2", false)
	assert.Empty(t, m.dataCompatPause(), "node2 no longer ignored")

	ignorePeer(m, "node2", true)
	m.onForgetPeer(&msgbus.ForgetPeer{Node: "node2"})
	assert.Empty(t, m.dataCompatPause(), "node2 forgotten")
}

// An orchestration asked of an object paused is refused, as it would read
// the frozen data of the ignored peer and not reach it, but the abort of the
// one in progress.
func TestAnOrchestrationOfAPausedObjectIsRefused(t *testing.T) {
	pub := &pubSpy{}
	m := newTestManager(pub)
	m.instConfig.Scope = []string{"node1", "node2"}
	ignorePeer(m, "node2", true)

	started := instance.MonitorGlobalExpectStarted
	m.onSetInstanceMonitor(&msgbus.SetInstanceMonitor{
		Path:  m.path,
		Node:  m.localhost,
		Value: instance.MonitorUpdate{GlobalExpect: &started, CandidateOrchestrationID: uuid.New()},
	})
	assert.Equal(t, instance.MonitorGlobalExpectNone, m.state.GlobalExpect)
	var refused *msgbus.ObjectOrchestrationRefused
	for _, msg := range pub.msgs {
		if v, ok := msg.(*msgbus.ObjectOrchestrationRefused); ok {
			refused = v
		}
	}
	require.NotNil(t, refused)
	assert.Contains(t, refused.Reason, "--local")

	aborted := instance.MonitorGlobalExpectAborted
	m.onSetInstanceMonitor(&msgbus.SetInstanceMonitor{
		Path:  m.path,
		Node:  m.localhost,
		Value: instance.MonitorUpdate{GlobalExpect: &aborted, CandidateOrchestrationID: uuid.New()},
	})
	assert.Equal(t, instance.MonitorGlobalExpectAborted, m.state.GlobalExpect, "an abort is accepted")
}

// The boot start of an object paused is not decided on the frozen data of
// the ignored peer: it starts nothing, and is closed saying why.
func TestTheBootStartOfAPausedObjectIsClosed(t *testing.T) {
	m := newBootStartTestManager(instance.MonitorStateIdle)
	ignorePeer(m, "node2", true)
	// onChange computed the leader again, from no object status.
	m.state.IsLeader = true
	m.orchestrateBootStart()
	assert.False(t, m.isBootStartPending)
	assert.Equal(t, instance.MonitorStateIdle, m.state.State, "nothing started")
	assert.Contains(t, m.bootStartNoopReason(), "runs another data format level")
}

package imon

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/agentinfo"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/provisioned"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/daemon/msgbus"
)

func ignorePeer(m *Manager, peer string, ignored bool) {
	m.onHeartbeatPeerCompatUpdated(&msgbus.HeartbeatPeerCompatUpdated{
		Node:  peer,
		Value: node.PeerCompat{DataCompat: agentinfo.DataCompat + 1, IsIgnored: ignored},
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

// newPausedWithFrozenPeerManager returns the manager of node1 that accepted
// the abort of an orchestration node2 ran as node2 became ignored: the
// instance monitor of node2 is the last applied, frozen, in that
// orchestration and stamped before the abort.
func newPausedWithFrozenPeerManager() (*Manager, uuid.UUID) {
	m := newTestManager(&pubSpy{})
	m.waitConvergedOrchestrationMsg = make(map[string]string)
	m.scopeNodes = []string{"node1", "node2"}
	m.instConfig.Scope = m.scopeNodes
	ignorePeer(m, "node2", true)
	running := uuid.New()
	m.instMonitor["node2"] = instance.Monitor{
		State:                 instance.MonitorStateStartProgress,
		GlobalExpect:          instance.MonitorGlobalExpectStarted,
		GlobalExpectUpdatedAt: dataCompatT0,
		OrchestrationID:       running,
	}
	m.state.GlobalExpect = instance.MonitorGlobalExpectAborted
	m.state.GlobalExpectUpdatedAt = dataCompatT0.Add(time.Second)
	m.state.OrchestrationID = uuid.New()
	m.state.OrchestrationIsDone = true
	return m, running
}

// The abort of an orchestration, the one left to a paused object, ends
// without the peer ignored: its frozen monitor is not waited for, to see
// the abort propagated, done, or cleared.
func TestTheAbortOfAPausedObjectDoesNotWaitForTheIgnoredPeer(t *testing.T) {
	m, running := newPausedWithFrozenPeerManager()
	assert.True(t, m.isConvergedGlobalExpect(), "the abort is not waited to propagate to node2")
	assert.True(t, m.orchestrationIsDoneOnAll(), "node2 is not waited to be done")
	assert.Empty(t, m.peersHolding(running.String()), "node2 is not waited to clear")

	ignorePeer(m, "node2", false)
	assert.False(t, m.isConvergedGlobalExpect(), "node2 back is waited for again")
	assert.False(t, m.orchestrationIsDoneOnAll())
	assert.Equal(t, []string{"node2"}, m.peersHolding(running.String()))
}

// The global expect of a peer ignored is not adopted, however recent: its
// monitor is frozen, and the request it holds is no request of now.
func TestTheGlobalExpectOfAnIgnoredPeerIsNotAdopted(t *testing.T) {
	m, _ := newPausedWithFrozenPeerManager()
	m.state.GlobalExpect = instance.MonitorGlobalExpectNone
	m.state.GlobalExpectUpdatedAt = time.Time{}
	m.state.OrchestrationID = uuid.Nil
	m.convergeGlobalExpectFromRemote()
	assert.Equal(t, instance.MonitorGlobalExpectNone, m.state.GlobalExpect)

	ignorePeer(m, "node2", false)
	m.convergeGlobalExpectFromRemote()
	assert.Equal(t, instance.MonitorGlobalExpectStarted, m.state.GlobalExpect, "node2 back is read again")
}

var dataCompatT0 = time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)

// A peer ignored whose instance monitor this node never held, as a node
// restarted at another level holds none of its peers, is not waited for
// either: none is to come.
func TestTheAbortDoesNotWaitForTheMonitorOfAnIgnoredPeer(t *testing.T) {
	m, _ := newPausedWithFrozenPeerManager()
	delete(m.instMonitor, "node2")
	m.state.GlobalExpect = instance.MonitorGlobalExpectStarted
	m.nodeMonitor = map[string]node.Monitor{"node2": {State: node.MonitorStateIdle}}
	assert.True(t, m.isConvergedGlobalExpect())

	ignorePeer(m, "node2", false)
	assert.False(t, m.isConvergedGlobalExpect(), "node2 back is waited for again")
}

// An orchestration an ignored peer did not end, its global expect taken
// before its data was ignored, fails: it is not waited for, and it never
// took its part. The abort does not, nor an orchestration the peer was done
// with before.
func TestAnOrchestrationAnIgnoredPeerDidNotEndFails(t *testing.T) {
	newManager := func(globalExpect instance.MonitorGlobalExpect, peerDone bool) *Manager {
		m := newTestManager(&pubSpy{})
		m.scopeNodes = []string{"node1", "node2"}
		m.instConfig.Scope = m.scopeNodes
		id := uuid.New()
		m.state.GlobalExpect = globalExpect
		m.state.OrchestrationID = id
		m.state.OrchestrationIsDone = true
		m.instMonitor["node2"] = instance.Monitor{
			State:               instance.MonitorStateIdle,
			GlobalExpect:        globalExpect,
			OrchestrationID:     id,
			OrchestrationIsDone: peerDone,
		}
		ignorePeer(m, "node2", true)
		m.orchestrationPending = &msgbus.ObjectOrchestrationEnd{ID: id.String(), GlobalExpect: globalExpect}
		m.setOrchestrationVerdict()
		return m
	}

	m := newManager(instance.MonitorGlobalExpectStopped, false)
	assert.True(t, m.orchestrationPending.Failed)
	assert.Equal(t, "node node2 runs another data format level: it did not take part", m.orchestrationPending.Error)

	m = newManager(instance.MonitorGlobalExpectStopped, true)
	assert.False(t, m.orchestrationPending.Failed, "node2 was done before")

	m = newManager(instance.MonitorGlobalExpectAborted, false)
	assert.False(t, m.orchestrationPending.Failed, "the abort")

	m = newManager(instance.MonitorGlobalExpectStopped, false)
	delete(m.instMonitor, "node2")
	m.orchestrationPending.Failed = false
	m.setOrchestrationVerdict()
	assert.True(t, m.orchestrationPending.Failed, "no monitor of node2 held")
}

// The monitor action switch of a resource down, its restarts used, is held
// while the orchestration of the object is paused, no peer taking the
// object over: the instance is left as it is, nothing announced. It is
// planned once the pause is over, the resource still down.
func TestTheMonitorSwitchHeldInAPauseIsPlannedAfter(t *testing.T) {
	m, restartedAt := newRestartedTestManager()
	m.instStatus["node1"] = localStatusWithIP0(status.Down, restartedAt.Add(time.Second))
	m.initialMonitorAction = instance.MonitorActionSwitch
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	m.ctx = ctx
	m.scopeNodes = []string{"node1", "node2"}
	m.instConfig.Scope = m.scopeNodes
	var states []instance.MonitorState
	testQueueAction = func(newState, successState, errorState instance.MonitorState) {
		states = []instance.MonitorState{newState, successState, errorState}
	}
	t.Cleanup(func() { testQueueAction = nil })
	publisher := m.publisher.(*pubSpy)

	ignorePeer(m, "node2", true)
	publisher.msgs = nil
	m.orchestrateResourceRestart()
	m.orchestrateResourceRestart()
	assert.Nil(t, states, "nothing queued")
	assert.Equal(t, instance.MonitorLocalExpectStarted, m.state.LocalExpect, "not evicted")
	for _, msg := range publisher.msgs {
		_, ok := msg.(*msgbus.InstanceMonitorAction)
		assert.False(t, ok, "no monitor action announced")
	}

	ignorePeer(m, "node2", false)
	m.orchestrateResourceRestart()
	assert.Equal(t, []instance.MonitorState{instance.MonitorStateStopProgress, instance.MonitorStateEvicted, instance.MonitorStateStopFailure}, states, "the switch")
	assert.Equal(t, instance.MonitorLocalExpectNone, m.state.LocalExpect, "its monitor disabled by the switch")
}

// A peer seen done with the orchestration, then cleared, as a peer clears
// once every node is done, maybe before the verdict here, then ignored, took
// its part: the orchestration does not fail on its cleared monitor held.
// One never seen done still fails it.
func TestAnOrchestrationAnIgnoredPeerClearedAfterDoneSucceeds(t *testing.T) {
	newManager := func(peerSeenDone bool) *Manager {
		m := newTestManager(&pubSpy{})
		m.scopeNodes = []string{"node1", "node2"}
		m.instConfig.Scope = m.scopeNodes
		id := uuid.New()
		m.state.GlobalExpect = instance.MonitorGlobalExpectStopped
		m.state.OrchestrationID = id
		m.state.OrchestrationIsDone = true
		m.orchestrationPending = &msgbus.ObjectOrchestrationEnd{ID: id.String(), GlobalExpect: instance.MonitorGlobalExpectStopped}
		apply := func(mon instance.Monitor) {
			m.onRemoteInstanceMonitorUpdated(&msgbus.InstanceMonitorUpdated{Node: "node2", Value: mon})
		}
		apply(instance.Monitor{State: instance.MonitorStateIdle, GlobalExpect: instance.MonitorGlobalExpectStopped, OrchestrationID: id, OrchestrationIsDone: peerSeenDone})
		apply(instance.Monitor{State: instance.MonitorStateIdle})
		ignorePeer(m, "node2", true)
		m.setOrchestrationVerdict()
		return m
	}

	m := newManager(true)
	assert.False(t, m.orchestrationPending.Failed, "node2 was seen done: %s", m.orchestrationPending.Error)

	m = newManager(false)
	assert.True(t, m.orchestrationPending.Failed, "node2 never seen done")
}

// While a peer is ignored, a drbd is not promoted, as the peer may have it
// primary, and the other resources are restarted, which needs no peer. The
// restart of the drbd planned before is dropped, with its retry given back.
func TestOnlyThePromotionsAreHeldInADataCompatPause(t *testing.T) {
	m := newRestartTestManager(status.Warn, status.Down)
	m.regularResourceOrchestrate.log = m.log
	m.standbyResourceOrchestrate.log = m.log
	m.regularResourceOrchestrate.scheduled = make(map[string]bool)
	m.standbyResourceOrchestrate.scheduled = make(map[string]bool)
	m.cmdC = make(chan any, 1)
	t.Cleanup(m.regularResourceOrchestrate.cancelSchedule)
	t.Cleanup(m.standbyResourceOrchestrate.cancelSchedule)
	delay := time.Hour
	m.instConfig.ActorConfig = &instance.ActorConfig{Resources: instance.ResourceConfigs{
		"disk#1": {IsStandby: true, IsMonitored: true, Restart: 2, RestartDelay: &delay},
		"app#1":  {Restart: 2, RestartDelay: &delay},
	}}
	m.instConfig.Scope = []string{"node1", "node2"}
	m.state.Resources = instance.ResourceMonitors{}
	for _, rid := range []string{"disk#1", "app#1"} {
		m.state.Resources.Set(rid, instance.ResourceMonitor{Restart: &instance.ResourceMonitorRestart{Remaining: 2, LastAt: time.Now()}})
	}
	setApp := func(s status.T) {
		m.instStatus[m.localhost] = instance.Status{Avail: status.Warn, Provisioned: provisioned.True, UpdatedAt: time.Now(), Resources: instance.ResourceStatuses{
			"disk#1": {Status: status.Standby, IsStandby: true},
			"app#1":  {Status: s},
			"fs#1":   {Status: status.Up},
		}}
	}
	remaining := func(rid string) int { return m.state.Resources.Get(rid).Restart.Remaining }

	setApp(status.Up)
	m.orchestrateResourceRestart()
	require.True(t, m.isRestartScheduled("disk#1"))
	require.Equal(t, 1, remaining("disk#1"))

	ignorePeer(m, "node2", true)
	setApp(status.Down)
	m.orchestrateResourceRestart()
	assert.False(t, m.isRestartScheduled("disk#1"), "the promotion is held")
	assert.Equal(t, 2, remaining("disk#1"), "its retry is given back")
	assert.True(t, m.isRestartScheduled("app#1"), "a restart needing no peer goes on")

	rmon := m.state.Resources.Get("disk#1")
	rmon.Restart.Remaining = 0
	m.state.Resources.Set("disk#1", *rmon)
	m.orchestrateResourceRestart()
	assert.Zero(t, m.state.MonitorActionExecutedAt, "nor is the monitor action run for it")
	assert.Equal(t, 0, remaining("disk#1"), "nor its restarts given back")

	rmon.Restart.Remaining = 2
	m.state.Resources.Set("disk#1", *rmon)
	ignorePeer(m, "node2", false)
	m.orchestrateResourceRestart()
	assert.True(t, m.isRestartScheduled("disk#1"), "it is planned again after the pause")
}

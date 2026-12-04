package imon

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/placement"
	"github.com/opensvc/om3/v3/core/provisioned"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/status"
)

// The monitor action switch stops the instance for a monitored resource it
// found down: the stop lands it in evicted, and not start failed, no start
// having failed, with the resource it was evicted for as the reason.
func TestTheSwitchEvictsTheInstance(t *testing.T) {
	m := newProvisionedTestManager(instance.MonitorStateIdle)
	m.state.GlobalExpect = instance.MonitorGlobalExpectNone
	m.instConfig.ActorConfig = &instance.ActorConfig{}
	m.instStatus[m.localhost] = instance.Status{
		Avail:     status.Down,
		Resources: instance.ResourceStatuses{"fs#1": resource.Status{Status: status.Down}},
	}
	var states []instance.MonitorState
	testQueueAction = func(newState, successState, errorState instance.MonitorState) {
		states = []instance.MonitorState{newState, successState, errorState}
	}
	t.Cleanup(func() { testQueueAction = nil })

	m.doMonitorAction("fs#1", instance.MonitorActionSwitch)
	require.Equal(t, []instance.MonitorState{instance.MonitorStateStopProgress, instance.MonitorStateEvicted, instance.MonitorStateStopFailure}, states)

	m.state.State = instance.MonitorStateStopProgress
	m.endAction(cmdOrchestrate{state: instance.MonitorStateStopProgress, newState: instance.MonitorStateEvicted})
	assert.Equal(t, instance.MonitorStateEvicted, m.state.State)
	assert.Equal(t, "stopped by the monitor action switch: fs#1 down", m.state.StateReason)
	assert.Equal(t, "evicted", m.state.State.String())
	assert.True(t, m.state.State.IsOneOf(instance.MonitorStatesFailure...), "the orchestrations and the sessions end on it as on a start failed")
}

// An evicted instance is left out of the placement as one whose start
// failed, until the object is up, on another node then, which sets it idle
// as it does a start failed: the node is a candidate again.
func TestAnEvictedInstanceIsNoCandidate(t *testing.T) {
	m := newProvisionedTestManager(instance.MonitorStateEvicted)
	m.state.GlobalExpect = instance.MonitorGlobalExpectNone
	m.objStatus.PlacementPolicy = placement.NodesOrder
	m.scopeNodes = []string{m.localhost, "node2"}
	m.instStatus[m.localhost] = instance.Status{Avail: status.Down, Provisioned: provisioned.True}
	m.instStatus["node2"] = instance.Status{Avail: status.Down, Provisioned: provisioned.True}
	m.instMonitor[m.localhost] = m.state
	m.instMonitor["node2"] = instance.Monitor{State: instance.MonitorStateIdle, GlobalExpect: instance.MonitorGlobalExpectNone}

	notStarted, ok := m.IsInstanceNotStarted(m.localhost)
	require.True(t, ok)
	assert.True(t, notStarted)
	assert.Equal(t, []string{"node2"}, m.leaderCandidates())

	m.instMonitor["node2"] = instance.Monitor{State: instance.MonitorStateStartFailure, GlobalExpect: instance.MonitorGlobalExpectNone}
	assert.Empty(t, m.leaderCandidates(), "evicted and start failed alike")

	m.clearStartFailed()
	assert.Equal(t, instance.MonitorStateEvicted, m.state.State, "the object is not up yet")
	m.objStatus.Avail = status.Up
	m.clearStartFailed()
	assert.Equal(t, instance.MonitorStateIdle, m.state.State, "up on another node")
}

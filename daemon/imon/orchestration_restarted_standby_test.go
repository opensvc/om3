package imon

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/status"
)

// newForcedRestartOrchestrationTestManager is newRestartOrchestrationTestManager
// for a forced restart, the one that shuts the instance down, its standby
// resources too, and starts them again.
func newForcedRestartOrchestrationTestManager(state instance.MonitorState, avail status.T) *Manager {
	m := newRestartOrchestrationTestManager(state, avail)
	m.state.GlobalExpectOptions = instance.MonitorGlobalExpectOptionsRestarted{Force: true}
	return m
}

// An instance with standby resources is stdby down once shut down, never
// down: a shutdown that failed leaving it so did shut it down, and the forced
// restart goes on to its start.
func TestAForcedRestartGoesOnFromAShutdownFailureOfAStandbyDownInstance(t *testing.T) {
	m := newForcedRestartOrchestrationTestManager(instance.MonitorStateShutdownFailure, status.StandbyDown)
	m.orchestrateRestarted()
	require.False(t, m.state.OrchestrationIsDone)
	require.Equal(t, instance.MonitorStateShutdownSuccess, m.state.State)
}

// The start of a forced restart is a start of the standby resources: one
// that failed leaving the instance stdby up did what a successful one does,
// and the instance is restarted.
func TestAForcedRestartSucceedsOnAStartFailureOfAStandbyUpInstance(t *testing.T) {
	m := newForcedRestartOrchestrationTestManager(instance.MonitorStateStartFailure, status.StandbyUp)
	m.orchestrateRestarted()
	require.True(t, m.state.OrchestrationIsDone, "the orchestration must end")
	require.Equal(t, instance.MonitorStateIdle, m.state.State, "the start failure must be cleared: the standby resources are up")
	require.Equal(t, instance.MonitorLocalExpectStarted, m.state.LocalExpect)
}

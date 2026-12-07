package imon

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/provisioned"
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

// The start of a forced restart of an instance found stdby up is a start of
// the standby resources: one that failed leaving the instance stdby up did
// what a successful one does, and the instance is restarted.
func TestAForcedRestartSucceedsOnAStartFailureOfAStandbyUpInstance(t *testing.T) {
	m := newForcedRestartOrchestrationTestManager(instance.MonitorStateStartFailure, status.StandbyUp)
	m.restartStandbyOnly = true
	m.orchestrateRestarted()
	require.True(t, m.state.OrchestrationIsDone, "the orchestration must end")
	require.Equal(t, instance.MonitorStateIdle, m.state.State, "the start failure must be cleared: the standby resources are up")
	require.Equal(t, instance.MonitorLocalExpectStarted, m.state.LocalExpect)
}

// The start of a forced restart of an instance found up is a start of the
// instance: one that failed leaving it stdby up left its other resources
// down, and the restart ends failed.
func TestAForcedRestartFailsOnAStartFailureOfAnInstanceFoundUpLeftStandbyUp(t *testing.T) {
	m := newForcedRestartOrchestrationTestManager(instance.MonitorStateStartFailure, status.StandbyUp)
	m.orchestrateRestarted()
	require.True(t, m.state.OrchestrationIsDone, "the orchestration must end")
	require.Equal(t, instance.MonitorStateStartFailure, m.state.State, "the failure must linger")
}

// crmActions records the crm commands the manager runs, none of them run.
func crmActions(t *testing.T) *[]string {
	t.Helper()
	calls := make([]string, 0)
	testCRMAction = func(_ string, cmdArgs ...string) error {
		calls = append(calls, strings.Join(cmdArgs, " "))
		return nil
	}
	t.Cleanup(func() { testCRMAction = nil })
	return &calls
}

// A forced restart is for the standby resources to be restarted too: the
// instance found up is shut down, then started, all of it. It used to get its
// standby resources started only, and was said restarted with the others
// down. The instance found stdby up, as the one of a failover object on the
// node not running it, gets its standby resources started and no more.
func TestAForcedRestartStartsWhatItFoundUp(t *testing.T) {
	for _, c := range []struct {
		avail  status.T
		action string
	}{
		{status.Up, "start"},
		{status.Warn, "start"},
		{status.StandbyUp, "startstandby"},
	} {
		t.Run(c.avail.String(), func(t *testing.T) {
			m := newForcedRestartOrchestrationTestManager(instance.MonitorStateReady, c.avail)
			queued := queuedActions(t)
			m.orchestrateRestarted()
			require.Equal(t, []instance.MonitorState{instance.MonitorStateShutdownProgress}, *queued)

			// Shut down, the instance is stdby down whatever it was.
			m.state.State = instance.MonitorStateShutdownSuccess
			m.instStatus[m.localhost] = instance.Status{Avail: status.StandbyDown, Provisioned: provisioned.True}
			calls := crmActions(t)
			m.orchestrateRestarted()
			require.Equal(t, []string{m.path.String() + " instance " + c.action}, *calls)
			require.Equal(t, instance.MonitorStateRestarted, m.state.State)
		})
	}
}

// A restart forced after one of an instance found stdby up decides again
// what to start, from the avail it finds.
func TestAForcedRestartDecidesWhatToStartEachTime(t *testing.T) {
	m := newForcedRestartOrchestrationTestManager(instance.MonitorStateReady, status.Up)
	m.restartStandbyOnly = true
	queuedActions(t)
	m.orchestrateRestarted()
	require.False(t, m.restartStandbyOnly)
}

package imon

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/priority"
	"github.com/opensvc/om3/v3/core/provisioned"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/daemon/msgbus"
)

// newRestartOrchestrationTestManager returns a manager with a restart orchestration
// running on it, its instance in the state and avail given.
func newRestartOrchestrationTestManager(state instance.MonitorState, avail status.T) *Manager {
	m := newProvisionedTestManager(state)
	m.state.GlobalExpect = instance.MonitorGlobalExpectRestarted
	m.instStatus[m.localhost] = instance.Status{Avail: avail, Provisioned: provisioned.True}
	return m
}

// A restart ends on the instance whose stop or start failed: the instance
// monitor retries no failed action, so the orchestration ran until aborted,
// and its requester was told aborted, not failed (card 349). The failure
// lingers, for the verdict of the orchestration and for the operator.
func TestARestartEndsOnAFailedAction(t *testing.T) {
	for _, c := range []struct {
		state instance.MonitorState
		avail status.T
	}{
		{instance.MonitorStateStartFailure, status.Down},
		{instance.MonitorStateStartFailure, status.Warn},
		{instance.MonitorStateEvicted, status.Down},
		{instance.MonitorStateStopFailure, status.Up},
		{instance.MonitorStateStopFailure, status.Warn},
		{instance.MonitorStateStartFailure, status.StandbyUp},
		{instance.MonitorStateShutdownFailure, status.StandbyUp},
		{instance.MonitorStateShutdownFailure, status.Warn},
	} {
		t.Run(c.state.String()+" "+c.avail.String(), func(t *testing.T) {
			m := newRestartOrchestrationTestManager(c.state, c.avail)
			m.orchestrationPending = &msgbus.ObjectOrchestrationEnd{ID: m.state.OrchestrationID.String(), GlobalExpect: instance.MonitorGlobalExpectRestarted}
			m.scopeNodes = []string{m.localhost}

			m.orchestrateRestarted()
			require.True(t, m.state.OrchestrationIsDone, "the orchestration must end")
			require.Equal(t, c.state, m.state.State, "the failure must linger")

			m.setOrchestrationVerdict()
			require.True(t, m.orchestrationPending.Failed, "the orchestration must end failed")
			require.Contains(t, m.orchestrationPending.Error, c.state.String())
		})
	}
}

// A start can fail with the instance up all the same: the restart is done
// then, and ends as one whose start succeeded, the monitoring on.
func TestARestartSucceedsOnAStartFailureOfAnUpInstance(t *testing.T) {
	m := newRestartOrchestrationTestManager(instance.MonitorStateStartFailure, status.Up)

	m.orchestrateRestarted()
	require.True(t, m.state.OrchestrationIsDone, "the orchestration must end")
	require.Equal(t, instance.MonitorStateIdle, m.state.State, "the start failure must be cleared: the instance is up")
	require.Equal(t, instance.MonitorLocalExpectStarted, m.state.LocalExpect)
}

// The start of a restart runs in the loop of the monitor, which reads no
// status meanwhile, and the end of the stop before it may be read before the
// status that stop posted: the start failed, the status held was the up from
// before the stop, and the instance, down, was counted restarted, the restart
// ended done with no failure left (qatests 301.08.2). The failure is judged
// on a status taken after it, a refresh asked once.
func TestARestartJudgesAFailedStartOnAStatusTakenAfterIt(t *testing.T) {
	m := newRestartOrchestrationTestManager(instance.MonitorStateStopSuccess, status.Up)
	m.ctx = context.Background()
	m.updateLimiter = rate.NewLimiter(rate.Inf, 1)
	t.Cleanup(func() { instance.MonitorData.Unset(m.path, m.localhost) })
	m.instConfig.ActorConfig = &instance.ActorConfig{}
	m.needStatusQ = make(chan priority.T, 1)
	testCRMAction = func(string, ...string) error { return errors.New("exit status 1") }
	t.Cleanup(func() { testCRMAction = nil })
	// The status from before the stop: the one the stop posted is not
	// read yet.
	m.instStatus[m.localhost] = instance.Status{Avail: status.Up, Provisioned: provisioned.True, UpdatedAt: time.Now().Add(-time.Minute)}

	m.orchestrateRestarted()
	require.Equal(t, instance.MonitorStateStartFailure, m.state.State, "the start fails")
	failedAt := m.state.StateUpdatedAt
	require.False(t, failedAt.IsZero())

	// The delay timer orchestrates before the statuses queued are read.
	m.orchestrateRestarted()
	require.Equal(t, instance.MonitorStateStartFailure, m.state.State, "a status taken before the failure decides nothing")
	require.False(t, m.state.OrchestrationIsDone)
	require.Len(t, m.needStatusQ, 1, "a status refresh asked")

	// The status the stop posted is read: it is from before the start too.
	<-m.needStatusQ
	m.instStatus[m.localhost] = instance.Status{Avail: status.Down, Provisioned: provisioned.True, UpdatedAt: failedAt.Add(-time.Second)}
	m.orchestrateRestarted()
	require.False(t, m.state.OrchestrationIsDone)
	require.Empty(t, m.needStatusQ, "asked once")

	m.instStatus[m.localhost] = instance.Status{Avail: status.Down, Provisioned: provisioned.True, UpdatedAt: failedAt.Add(time.Second)}
	m.orchestrateRestarted()
	require.True(t, m.state.OrchestrationIsDone, "the orchestration must end")
	require.Equal(t, instance.MonitorStateStartFailure, m.state.State, "the failure must linger")
}

// A status taken after a start that failed, reading the instance up, still
// says the instance restarted.
func TestARestartSucceedsOnAStartFailureOfAnInstanceUpAfterIt(t *testing.T) {
	m := newRestartOrchestrationTestManager(instance.MonitorStateStartFailure, status.Up)
	failedAt := time.Now()
	m.state.StateUpdatedAt = failedAt
	m.instStatus[m.localhost] = instance.Status{Avail: status.Up, Provisioned: provisioned.True, UpdatedAt: failedAt.Add(time.Second)}

	m.orchestrateRestarted()
	require.True(t, m.state.OrchestrationIsDone, "the orchestration must end")
	require.Equal(t, instance.MonitorStateIdle, m.state.State, "the start failure must be cleared: the instance is up")
}

// A stop that failed is judged on a status taken after it too: the down
// held from before it would start an instance whose stop left it up.
func TestARestartJudgesAFailedStopOnAStatusTakenAfterIt(t *testing.T) {
	m := newRestartOrchestrationTestManager(instance.MonitorStateStopFailure, status.Down)
	failedAt := time.Now()
	m.state.StateUpdatedAt = failedAt
	m.instStatus[m.localhost] = instance.Status{Avail: status.Down, Provisioned: provisioned.True, UpdatedAt: failedAt.Add(-time.Second)}
	m.orchestrateRestarted()
	require.Equal(t, instance.MonitorStateStopFailure, m.state.State, "a status taken before the failure decides nothing")
	require.True(t, m.restartStatusAskedFor.Equal(failedAt), "a status refresh asked")

	m.instStatus[m.localhost] = instance.Status{Avail: status.Up, Provisioned: provisioned.True, UpdatedAt: failedAt.Add(time.Second)}
	m.orchestrateRestarted()
	require.True(t, m.state.OrchestrationIsDone, "the orchestration must end")
	require.Equal(t, instance.MonitorStateStopFailure, m.state.State, "the failure must linger")
}

// A stop can fail with the instance down all the same: the restart goes on
// to its start, as the stop half of a placement does.
func TestARestartGoesOnFromAStopFailureOfADownInstance(t *testing.T) {
	m := newRestartOrchestrationTestManager(instance.MonitorStateStopFailure, status.Down)
	m.orchestrateRestarted()
	require.False(t, m.state.OrchestrationIsDone)
	require.Equal(t, instance.MonitorStateStopSuccess, m.state.State)

	m = newRestartOrchestrationTestManager(instance.MonitorStateShutdownFailure, status.Down)
	m.orchestrateRestarted()
	require.False(t, m.state.OrchestrationIsDone)
	require.Equal(t, instance.MonitorStateShutdownSuccess, m.state.State)
}

// A stop skips the standby resources: stdby up is where it leaves an instance
// with some, the others down, and a stop that failed leaving it so did stop
// it. The restart goes on to its start, as the stopped orchestration reads
// the instance stopped. It ended failed, the object left down.
func TestARestartGoesOnFromAStopFailureOfAStandbyUpInstance(t *testing.T) {
	m := newRestartOrchestrationTestManager(instance.MonitorStateStopFailure, status.StandbyUp)
	require.True(t, m.isLocalStopped())
	m.orchestrateRestarted()
	require.False(t, m.state.OrchestrationIsDone)
	require.Equal(t, instance.MonitorStateStopSuccess, m.state.State)
}

// A restart is rolling for the object to stay up: the instances after one
// whose restart failed are left running, done with the orchestration, rather
// than restarted into the same failure. They waited for good, the failed one
// never done.
func TestARestartFailedLeavesTheNextInstancesRunning(t *testing.T) {
	m := newRestartOrchestrationTestManager(instance.MonitorStateWaitPriors, status.Up)
	m.priors = []string{"node2"}
	m.instMonitor["node2"] = instance.Monitor{State: instance.MonitorStateStartProgress, OrchestrationID: m.state.OrchestrationID}
	m.orchestrateRestarted()
	require.Equal(t, instance.MonitorStateWaitPriors, m.state.State, "the prior is not done yet")

	m.instMonitor["node2"] = instance.Monitor{State: instance.MonitorStateStartFailure, OrchestrationID: m.state.OrchestrationID, OrchestrationIsDone: true}
	queued := queuedActions(t)
	m.orchestrateRestarted()
	require.True(t, m.state.OrchestrationIsDone, "the orchestration must end")
	require.Equal(t, instance.MonitorStateIdle, m.state.State)
	require.Empty(t, *queued, "no stop must be queued")
}

// The instances after one restarted, or done as it was down, are restarted.
func TestARestartGoesOnAfterAPriorDone(t *testing.T) {
	m := newRestartOrchestrationTestManager(instance.MonitorStateWaitPriors, status.Up)
	m.priors = []string{"node2"}
	m.instMonitor["node2"] = instance.Monitor{State: instance.MonitorStateIdle, OrchestrationID: m.state.OrchestrationID, OrchestrationIsDone: true}
	m.orchestrateRestarted()
	require.Equal(t, instance.MonitorStateReady, m.state.State)
}

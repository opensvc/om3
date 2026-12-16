package imon

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/daemon/msgbus"
)

// newPlacedAtTestManager returns the manager of the node an object is placed
// on, waiting in the stopped state for the source to hand it over, the
// source done with its part.
func newPlacedAtTestManager(objAvail, localAvail, peerAvail status.T) *Manager {
	m := newTestManager(&pubSpy{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m.ctx = ctx
	m.state.State = instance.MonitorStateStopSuccess
	m.state.GlobalExpect = instance.MonitorGlobalExpectPlacedAt
	m.state.OrchestrationID = uuid.New()
	m.objStatus.Avail = objAvail
	m.waitConvergedOrchestrationMsg = make(map[string]string)
	m.instStatus[m.localhost] = instance.Status{Avail: localAvail}
	m.instStatus["node2"] = instance.Status{Avail: peerAvail}
	m.instMonitor["node2"] = instance.Monitor{
		State:               instance.MonitorStateIdle,
		OrchestrationID:     m.state.OrchestrationID,
		OrchestrationIsDone: true,
	}
	return m
}

// A live move brings the container to the destination running, with no
// start: the object is up there when the source is done, which is the
// placement reached, not a start that failed.
func TestAPlacementAMoveHandedOverIsReached(t *testing.T) {
	m := newPlacedAtTestManager(status.Up, status.Up, status.Down)
	m.orchestrateFailoverPlacedStartFromStopped()
	require.Equal(t, instance.MonitorStateStartSuccess, m.state.State)
	require.False(t, m.state.OrchestrationIsDone, "the started state ends it, as for any start")
}

// The source still holding the object up once it is done is a stop that did
// not happen, and the placement ends on it, once the status of the source
// had placedStatusGrace to come.
func TestAPlacementTheSourceDidNotHandOverEnds(t *testing.T) {
	m := newPlacedAtTestManager(status.Up, status.Down, status.Up)
	m.orchestrateFailoverPlacedStartFromStopped()
	require.Equal(t, instance.MonitorStateStopSuccess, m.state.State, "waits for the status of the source")
	require.False(t, m.state.OrchestrationIsDone)

	elapsePlacedStatusWait(&m.placedGiveUpWait)
	m.orchestrateFailoverPlacedStartFromStopped()
	require.Equal(t, instance.MonitorStateIdle, m.state.State)
	require.True(t, m.state.OrchestrationIsDone)
	require.True(t, m.placedGiveUpWait.since.IsZero(), "the wait ends with it")
}

// elapsePlacedStatusWait moves the start of the wait w placedStatusGrace in
// the past.
func elapsePlacedStatusWait(w *placedStatusWait) {
	w.since = w.since.Add(-placedStatusGrace - time.Second)
}

// receiveInstanceStatus has the monitor receive the status of the instance
// of node, the object avail objAvail with it, as the object monitor sends it.
func receiveInstanceStatus(m *Manager, node string, avail, objAvail status.T) {
	objStatus := m.objStatus
	objStatus.Avail = objAvail
	m.onMyObjectStatusUpdated(&msgbus.ObjectStatusUpdated{
		Path:  m.path,
		Node:  m.localhost,
		Value: objStatus,
		SrcEv: &msgbus.InstanceStatusUpdated{
			Path:  m.path,
			Node:  node,
			Value: instance.Status{Avail: avail, UpdatedAt: time.Now()},
		},
	})
}

// The destination reads the source done before the status of its instance
// stopped, as an older source says done as its stop ends: it waits for that
// status, and starts on it.
func TestADestinationWaitsForTheStatusOfTheSourceDone(t *testing.T) {
	m := newPlacedAtTestManager(status.Up, status.Down, status.Up)
	queued := make([]instance.MonitorState, 0)
	testQueueAction = func(newState, _, _ instance.MonitorState) {
		queued = append(queued, newState)
	}
	t.Cleanup(func() { testQueueAction = nil })

	m.orchestrateFailoverPlacedStartFromStopped()
	require.Equal(t, instance.MonitorStateStopSuccess, m.state.State, "does not end the placement")
	require.False(t, m.state.OrchestrationIsDone)

	receiveInstanceStatus(m, "node2", status.Down, status.Down)
	m.orchestrateFailoverPlacedStartFromStopped()
	require.Equal(t, []instance.MonitorState{instance.MonitorStateStartProgress}, queued, "started")
	require.True(t, m.placedGiveUpWait.since.IsZero(), "the wait ends with the object down")
}

// newPlacedStopTestManager returns the manager of the source of a placement
// whose stop succeeded, its instance status the one of before the stop.
func newPlacedStopTestManager() (*Manager, *pubSpy) {
	pub := &pubSpy{}
	m := newTestManager(pub)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m.ctx = ctx
	m.outdatedTimer = stoppedTimer()
	m.state.State = instance.MonitorStateStopSuccess
	m.state.GlobalExpect = instance.MonitorGlobalExpectPlacedAt
	m.state.OrchestrationID = uuid.New()
	m.waitConvergedOrchestrationMsg = make(map[string]string)
	m.instStatus[m.localhost] = instance.Status{Avail: status.Up}
	return m, pub
}

// The source of a placement says done once its instance status says it
// stopped, not as the stop ends: the destination, reading the done first,
// found the object still up on the source, and ended the placement failed.
func TestAPlacementSourceSaysDoneOnItsStoppedStatus(t *testing.T) {
	m, _ := newPlacedStopTestManager()
	m.orchestrateFailoverPlacedStop()
	require.Equal(t, instance.MonitorStateStopSuccess, m.state.State)
	require.False(t, m.state.OrchestrationIsDone, "not done on the status of before the stop")

	receiveInstanceStatus(m, m.localhost, status.Down, status.Down)
	m.orchestrateFailoverPlacedStop()
	require.Equal(t, instance.MonitorStateIdle, m.state.State)
	require.True(t, m.state.OrchestrationIsDone)
	require.True(t, m.placedStopWait.since.IsZero(), "the wait ends with it")
}

// The status of the source not stopped after placedStatusGrace is
// refreshed, for a post of the stop that did not reach the daemon, and
// still not stopped after another is a stop that failed.
func TestAPlacementSourceRefreshesThenFailsTheStop(t *testing.T) {
	m, pub := newPlacedStopTestManager()
	m.orchestrateFailoverPlacedStop()
	require.Empty(t, pub.msgs, "no refresh at once: the status of the stop is likely on its way")

	elapsePlacedStatusWait(&m.placedStopWait)
	m.orchestrateFailoverPlacedStop()
	require.Equal(t, instance.MonitorStateStopSuccess, m.state.State)
	require.True(t, m.placedStopWait.refreshed)
	require.Len(t, pub.msgs, 1, "the status refreshed")
	require.IsType(t, &msgbus.InstanceStatusPost{}, pub.msgs[0])

	m.orchestrateFailoverPlacedStop()
	require.Equal(t, instance.MonitorStateStopSuccess, m.state.State, "the refresh has its grace")

	elapsePlacedStatusWait(&m.placedStopWait)
	m.orchestrateFailoverPlacedStop()
	require.Equal(t, instance.MonitorStateStopFailure, m.state.State)
	require.True(t, m.placedStopWait.since.IsZero())
}

// A wait left by an orchestration is not the one of the next: the next
// waits its full grace.
func TestAPlacedStatusWaitIsTheOneOfItsOrchestration(t *testing.T) {
	m, _ := newPlacedStopTestManager()
	m.orchestrateFailoverPlacedStop()
	elapsePlacedStatusWait(&m.placedStopWait)
	m.state.OrchestrationID = uuid.New()
	m.orchestrateFailoverPlacedStop()
	require.Equal(t, m.state.OrchestrationID, m.placedStopWait.orchestrationID, "a new wait")
	require.False(t, m.placedStopWait.refreshed, "a new wait, not refreshed")
	require.Equal(t, instance.MonitorStateStopSuccess, m.state.State)
}

// A system event is not worth a status refresh while an action of the object
// runs, here or on a peer: the action ends on a status of its own, and the
// event is likely its doing, read half way.
func TestNoEventRefreshWhileAnActionRuns(t *testing.T) {
	m := newTestManager(&pubSpy{})
	m.instMonitor["node2"] = instance.Monitor{State: instance.MonitorStateIdle}
	require.True(t, m.canRefreshOnEvent())

	m.instMonitor["node2"] = instance.Monitor{State: instance.MonitorStateStopProgress}
	require.False(t, m.canRefreshOnEvent(), "a peer stopping, as the source of a live move")

	m.instMonitor["node2"] = instance.Monitor{State: instance.MonitorStateIdle}
	m.state.State = instance.MonitorStateStartProgress
	require.False(t, m.canRefreshOnEvent(), "the local instance starting")
}

// A placement whose stop failed with the instance up, all of it, as a live
// move refused and rolled back, leaves the instance as it found it: idle, its
// monitoring and its restarts on.
func TestAPlacementStopFailedWithTheInstanceUpGoesBackToIdle(t *testing.T) {
	m := newPlacedAtTestManager(status.Up, status.Up, status.Down)
	m.state.State = instance.MonitorStateStopFailure
	m.state.LocalExpect = instance.MonitorLocalExpectNone
	m.orchestratePlacedStopFromStopFailure()
	require.Equal(t, instance.MonitorStateStopFailure, m.state.State, "failed until the orchestration ends, for it to say so")
	require.True(t, m.state.OrchestrationIsDone)

	m.endOrchestration()
	require.Equal(t, instance.MonitorStateIdle, m.state.State)
	require.Equal(t, instance.MonitorLocalExpectStarted, m.state.LocalExpect, "the monitoring back on")
}

// A stop failed half way, the instance partly up, is left to the operator,
// the monitoring off.
func TestAPlacementStopFailedHalfWayKeepsTheMonitoringOff(t *testing.T) {
	m := newPlacedAtTestManager(status.Warn, status.Warn, status.Down)
	m.state.State = instance.MonitorStateStopFailure
	m.state.LocalExpect = instance.MonitorLocalExpectNone
	m.orchestratePlacedStopFromStopFailure()
	require.Equal(t, instance.MonitorStateStopFailure, m.state.State)
	require.Equal(t, instance.MonitorLocalExpectNone, m.state.LocalExpect)
	require.True(t, m.state.OrchestrationIsDone)
}

// A placement whose stop failed leaving the instance stdby up ends failed,
// where a restart goes on: the stop may have failed on the final sync to the
// destination, which must not start on the older copy of the data.
func TestAPlacementStopFailedWithTheInstanceStandbyUpEndsFailed(t *testing.T) {
	m := newPlacedAtTestManager(status.StandbyUp, status.StandbyUp, status.StandbyUp)
	m.state.State = instance.MonitorStateStopFailure
	m.orchestratePlacedStopFromStopFailure()
	require.Equal(t, instance.MonitorStateStopFailure, m.state.State)
	require.True(t, m.state.OrchestrationIsDone)
}

// newWaitFilesTestManager returns the manager of the destination of a
// switch, node1, whose source node2 stopped listing the definition of a kvm
// domain the destination has not fetched: the definition the object was
// just given, which the status of the source listed first at the end of its
// stop. It records the actions queued.
func newWaitFilesTestManager(t *testing.T) (*Manager, string, *[]instance.MonitorState) {
	m := newPlacedAtTestManager(status.Down, status.Down, status.Up)
	m.state.GlobalExpectOptions = instance.MonitorGlobalExpectOptionsPlacedAt{Destination: []string{"node1"}}
	m.recordFilesSource("node2")
	name := filepath.Join(t.TempDir(), "vm.xml")
	m.instStatus["node2"] = instance.Status{Avail: status.Down, Resources: instance.ResourceStatuses{
		"container#1": {Status: status.Down, Files: resource.Files{{Name: name, Checksum: "new"}}},
	}}
	m.instStatus[m.localhost] = instance.Status{Avail: status.Down, Resources: instance.ResourceStatuses{
		"container#1": {Status: status.Down},
	}}
	queued := make([]instance.MonitorState, 0)
	testQueueAction = func(newState, _, _ instance.MonitorState) {
		queued = append(queued, newState)
	}
	t.Cleanup(func() { testQueueAction = nil })
	return m, name, &queued
}

// A destination with files pending does not start, and starts once fetched:
// it started without the definition the source listed, and failed on
// "definition not found".
func TestADestinationWithFilesPendingDoesNotStartStartsOnceFetched(t *testing.T) {
	m, name, queued := newWaitFilesTestManager(t)
	m.orchestrateFailoverPlacedStart()
	require.Equal(t, instance.MonitorStateWaitFiles, m.state.State)
	require.Empty(t, *queued, "not started")

	m.orchestrateFailoverPlacedStart()
	require.Equal(t, instance.MonitorStateWaitFiles, m.state.State, "still waiting")
	require.Empty(t, *queued)

	m.onFetchDone(cmdFetchDone{Files: ridFiles{{rid: "container#1", File: &resource.File{Name: name, Checksum: "new"}}}})
	m.orchestrateFailoverPlacedStart()
	require.Equal(t, []instance.MonitorState{instance.MonitorStateStartProgress}, *queued, "started once fetched")
	require.True(t, m.waitFilesSince.IsZero())
}

// A file the destination holds already in the version the source lists is
// not waited for.
func TestADestinationHoldingTheFilesStartsRightAway(t *testing.T) {
	m, name, queued := newWaitFilesTestManager(t)
	m.files.states[name] = ridFile{rid: "container#1", File: &resource.File{Name: name, Checksum: "new"}}
	m.orchestrateFailoverPlacedStart()
	require.Equal(t, []instance.MonitorState{instance.MonitorStateStartProgress}, *queued)
}

// The files not fetched after the timeout fail the placement, naming them
// and the source, the instance not started.
func TestADestinationWaitingForFilesTimesOut(t *testing.T) {
	m, name, queued := newWaitFilesTestManager(t)
	m.orchestrateFailoverPlacedStart()
	require.Equal(t, instance.MonitorStateWaitFiles, m.state.State)

	sources, files := m.pendingSourceFiles()
	require.Equal(t, []string{"node2"}, sources, "the source is named")
	require.Equal(t, []string{name}, files, "the file is named")

	m.waitFilesSince = time.Now().Add(-2 * waitFilesTimeout)
	m.orchestrateFailoverPlacedStart()
	require.Empty(t, *queued, "not started anyway")
	require.Equal(t, instance.MonitorStateStartFailure, m.state.State)
	require.True(t, m.state.State.IsOneOf(instance.MonitorStatesFailure...), "a failed state says the switch failed")
	require.True(t, m.state.OrchestrationIsDone)
}

// An abort leaves the wait, the instance back to idle.
func TestAnAbortLeavesTheWaitForFiles(t *testing.T) {
	m, _, _ := newWaitFilesTestManager(t)
	m.orchestrateFailoverPlacedStart()
	require.Equal(t, instance.MonitorStateWaitFiles, m.state.State)
	m.orchestrateAborted()
	require.Equal(t, instance.MonitorStateIdle, m.state.State)
}

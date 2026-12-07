package imon

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/provisioned"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/core/topology"
	"github.com/opensvc/om3/v3/daemon/msgbus"
)

func newClearTestManager(pub *pubSpy) *Manager {
	m := newTestManager(pub)
	m.orchestrationClearTimer = stoppedTimer()
	return m
}

func ended(pub *pubSpy) *msgbus.ObjectOrchestrationEnd {
	for _, msg := range pub.msgs {
		if v, ok := msg.(*msgbus.ObjectOrchestrationEnd); ok {
			return v
		}
	}
	return nil
}

func refusedWith(pub *pubSpy, id uuid.UUID) *msgbus.ObjectOrchestrationRefused {
	for _, msg := range pub.msgs {
		if v, ok := msg.(*msgbus.ObjectOrchestrationRefused); ok && v.ID == id.String() {
			return v
		}
	}
	return nil
}

func acceptedWith(pub *pubSpy, id uuid.UUID) *msgbus.ObjectOrchestrationAccepted {
	for _, msg := range pub.msgs {
		if v, ok := msg.(*msgbus.ObjectOrchestrationAccepted); ok && v.ID == id.String() {
			return v
		}
	}
	return nil
}

// The end of an orchestration, which ends the wait of its requester, is
// announced once every peer cleared the orchestration: a next request asked
// at once to a peer found it still in progress there, and was refused.
func TestTheEndWaitsForThePeersToClear(t *testing.T) {
	pub := &pubSpy{}
	m := newClearTestManager(pub)
	id := uuid.New()
	m.state.OrchestrationID = id
	m.setNextPendingOrchestration()
	m.instMonitor["node2"] = instance.Monitor{OrchestrationID: id, OrchestrationIsDone: true}
	m.instMonitor["node3"] = instance.Monitor{}

	m.state.OrchestrationID = uuid.Nil
	m.endOrchestrationWhenPeersCleared()
	assert.Nil(t, ended(pub), "node2 still carries the orchestration")

	m.instMonitor["node2"] = instance.Monitor{}
	m.onOrchestrationClearCheck()
	e := ended(pub)
	require.NotNil(t, e, "every peer cleared it")
	assert.Equal(t, id.String(), e.ID)
}

// A peer that never clears, as one gone, does not hold the end beyond the
// timeout.
func TestTheEndIsAnnouncedOnTimeout(t *testing.T) {
	pub := &pubSpy{}
	m := newClearTestManager(pub)
	id := uuid.New()
	m.state.OrchestrationID = id
	m.setNextPendingOrchestration()
	m.instMonitor["node2"] = instance.Monitor{OrchestrationID: id}
	m.state.OrchestrationID = uuid.Nil
	m.endOrchestrationWhenPeersCleared()
	assert.Nil(t, ended(pub))

	m.orchestrationEndingSince = time.Now().Add(-orchestrationClearTimeout)
	m.onOrchestrationClearCheck()
	assert.NotNil(t, ended(pub))
}

// stopRequest asks the stop of the object under a new orchestration id.
func stopRequest() *msgbus.SetInstanceMonitor {
	stopped := instance.MonitorGlobalExpectStopped
	return &msgbus.SetInstanceMonitor{
		Value: instance.MonitorUpdate{GlobalExpect: &stopped, CandidateOrchestrationID: uuid.New()},
	}
}

// doneHere sets the monitor in an orchestration done here, not cleared as a
// peer is not seen done.
func doneHere(m *Manager) {
	m.state.OrchestrationID = uuid.New()
	m.state.GlobalExpect = instance.MonitorGlobalExpectStarted
	m.state.OrchestrationIsDone = true
}

// A request for a new orchestration received while the one before it is
// done here but not cleared is held, then taken on once it clears, as v2
// took a new request once the instances were idle, rather than refused as
// already in progress.
func TestARequestIsHeldUntilTheOrchestrationClears(t *testing.T) {
	pub := &pubSpy{}
	m := newClearTestManager(pub)
	doneHere(m)
	c := stopRequest()
	m.onSetInstanceMonitor(c)
	assert.Nil(t, refusedWith(pub, c.Value.CandidateOrchestrationID), "held, not refused")
	assert.Nil(t, acceptedWith(pub, c.Value.CandidateOrchestrationID))
	assert.Same(t, c, m.heldRequest)

	// The orchestration before clears.
	m.state.OrchestrationID = uuid.Nil
	m.state.GlobalExpect = instance.MonitorGlobalExpectNone
	m.state.OrchestrationIsDone = false
	m.onOrchestrationClearCheck()
	assert.Nil(t, m.heldRequest)
	assert.NotNil(t, acceptedWith(pub, c.Value.CandidateOrchestrationID))
	assert.Equal(t, c.Value.CandidateOrchestrationID, m.state.OrchestrationID)
	assert.Equal(t, instance.MonitorGlobalExpectStopped, m.state.GlobalExpect)
}

// A request held while the orchestration before it does not clear is
// refused as already in progress after the timeout.
func TestARequestHeldIsRefusedOnTimeout(t *testing.T) {
	pub := &pubSpy{}
	m := newClearTestManager(pub)
	doneHere(m)
	c := stopRequest()
	m.onSetInstanceMonitor(c)
	m.heldRequestSince = time.Now().Add(-heldRequestTimeout)
	m.onOrchestrationClearCheck()
	r := refusedWith(pub, c.Value.CandidateOrchestrationID)
	require.NotNil(t, r)
	assert.Contains(t, r.Reason, "already in progress")
	assert.Nil(t, m.heldRequest)
}

// An orchestration not done here refuses a new request at once, as before.
func TestARequestWhileInProgressIsRefused(t *testing.T) {
	pub := &pubSpy{}
	m := newClearTestManager(pub)
	doneHere(m)
	m.state.OrchestrationIsDone = false
	c := stopRequest()
	m.onSetInstanceMonitor(c)
	r := refusedWith(pub, c.Value.CandidateOrchestrationID)
	require.NotNil(t, r)
	assert.Contains(t, r.Reason, "already in progress")
	assert.Nil(t, m.heldRequest)
}

// An abort refuses the request held, and a newer request supersedes it.
func TestARequestHeldIsRefusedByAnAbortOrANewerOne(t *testing.T) {
	pub := &pubSpy{}
	m := newClearTestManager(pub)
	doneHere(m)
	first := stopRequest()
	m.onSetInstanceMonitor(first)
	second := stopRequest()
	m.onSetInstanceMonitor(second)
	r := refusedWith(pub, first.Value.CandidateOrchestrationID)
	require.NotNil(t, r)
	assert.Contains(t, r.Reason, "superseded")
	assert.Same(t, second, m.heldRequest)

	aborted := instance.MonitorGlobalExpectAborted
	m.onSetInstanceMonitor(&msgbus.SetInstanceMonitor{Value: instance.MonitorUpdate{GlobalExpect: &aborted, CandidateOrchestrationID: uuid.New()}})
	r = refusedWith(pub, second.Value.CandidateOrchestrationID)
	require.NotNil(t, r)
	assert.Equal(t, "aborted", r.Reason)
	assert.Nil(t, m.heldRequest)
}

// A request accepted by a node whose clock is behind the node that accepted
// the request before is stamped after it: the peers adopt it, rather than
// keep the request before, which the node adopted back, its request
// accepted and never run.
func TestARequestIsStampedAfterTheOneBefore(t *testing.T) {
	pub := &pubSpy{}
	m := newClearTestManager(pub)
	ahead := time.Now().Add(30 * time.Second)
	m.state.GlobalExpectUpdatedAt = ahead
	m.instMonitor["node2"] = instance.Monitor{GlobalExpect: instance.MonitorGlobalExpectNone, GlobalExpectUpdatedAt: ahead}
	c := stopRequest()
	m.onSetInstanceMonitor(c)
	require.NotNil(t, acceptedWith(pub, c.Value.CandidateOrchestrationID))
	assert.True(t, m.state.GlobalExpectUpdatedAt.After(ahead), "stamped after the request before")

	// A peer update carrying the request before does not take it back.
	m.convergeGlobalExpectFromRemote()
	assert.Equal(t, instance.MonitorGlobalExpectStopped, m.state.GlobalExpect)
	assert.Equal(t, c.Value.CandidateOrchestrationID, m.state.OrchestrationID)
}

// Two nodes accepting a request at once after the same stamp stamp them the
// same: both keep the one of the greater orchestration id. An orchestration
// ended here, its stamp kept and its id cleared, is not adopted back from a
// peer not done clearing it.
func TestEqualStampsConvergeOnTheGreaterID(t *testing.T) {
	stamp := time.Now()
	low := uuid.MustParse("00000000-0000-0000-0000-000000000001")
	high := uuid.MustParse("00000000-0000-0000-0000-000000000002")

	m := newClearTestManager(&pubSpy{})
	m.state.GlobalExpect = instance.MonitorGlobalExpectStarted
	m.state.GlobalExpectUpdatedAt = stamp
	m.state.OrchestrationID = low
	m.instMonitor["node2"] = instance.Monitor{GlobalExpect: instance.MonitorGlobalExpectStopped, GlobalExpectUpdatedAt: stamp, OrchestrationID: high}
	m.convergeGlobalExpectFromRemote()
	assert.Equal(t, high, m.state.OrchestrationID, "the greater id is kept")
	assert.Equal(t, instance.MonitorGlobalExpectStopped, m.state.GlobalExpect)

	m = newClearTestManager(&pubSpy{})
	m.state.GlobalExpect = instance.MonitorGlobalExpectNone
	m.state.GlobalExpectUpdatedAt = stamp
	m.instMonitor["node2"] = instance.Monitor{GlobalExpect: instance.MonitorGlobalExpectStarted, GlobalExpectUpdatedAt: stamp, OrchestrationID: high}
	m.convergeGlobalExpectFromRemote()
	assert.Equal(t, uuid.Nil, m.state.OrchestrationID, "ended here, not adopted back")
	assert.Equal(t, instance.MonitorGlobalExpectNone, m.state.GlobalExpect)
}

// The orchestration accepted here, displaced by the one of a peer accepted
// at once and stamped the same with a greater id, ends aborted rather than
// end as the one adopted does, under its id.
func TestAnOrchestrationDisplacedByConvergenceEndsAborted(t *testing.T) {
	pub := &pubSpy{}
	m := newClearTestManager(pub)
	stamp := time.Now()
	low := uuid.MustParse("00000000-0000-0000-0000-000000000001")
	high := uuid.MustParse("00000000-0000-0000-0000-000000000002")
	m.state.GlobalExpect = instance.MonitorGlobalExpectStarted
	m.state.GlobalExpectUpdatedAt = stamp
	m.state.OrchestrationID = low
	m.setNextPendingOrchestration()
	m.instMonitor["node2"] = instance.Monitor{GlobalExpect: instance.MonitorGlobalExpectStopped, GlobalExpectUpdatedAt: stamp, OrchestrationID: high}
	m.convergeGlobalExpectFromRemote()
	e := ended(pub)
	require.NotNil(t, e)
	assert.Equal(t, low.String(), e.ID)
	assert.True(t, e.Aborted)
	assert.Nil(t, m.orchestrationPending, "the one adopted ends on the node that accepted it")
}

// A node not having a request yet adopts it from the peer running it, not
// the end of it from a peer that ended it, both stamped the same.
func TestALaggingNodeAdoptsTheRequestRunning(t *testing.T) {
	stamp := time.Now()
	id := uuid.New()
	for range 20 {
		m := newClearTestManager(&pubSpy{})
		m.state.GlobalExpectUpdatedAt = stamp.Add(-time.Minute)
		m.instMonitor["node2"] = instance.Monitor{GlobalExpect: instance.MonitorGlobalExpectNone, GlobalExpectUpdatedAt: stamp}
		m.instMonitor["node3"] = instance.Monitor{GlobalExpect: instance.MonitorGlobalExpectStopped, GlobalExpectUpdatedAt: stamp, OrchestrationID: id}
		m.convergeGlobalExpectFromRemote()
		assert.Equal(t, instance.MonitorGlobalExpectStopped, m.state.GlobalExpect)
		assert.Equal(t, id, m.state.OrchestrationID)
	}
}

// A peer this node served the config to counts as starting before its
// config reaches this node by heartbeat: a purge went on without it, the
// leader first, and its instance was left (qatests 308). The count is
// bounded, and ends with its monitor seen out of init.
func TestAPeerServedTheConfigIsStarting(t *testing.T) {
	m := newClearTestManager(&pubSpy{})
	m.scopeNodes = []string{"node1", "node2"}
	m.nodeStatus = map[string]node.Status{"node2": {}}
	assert.Empty(t, m.peersStarting(), "no config of node2, none served")

	m.onInstanceConfigServed(&msgbus.InstanceConfigServed{Path: m.path, Node: "node2"})
	assert.Equal(t, []string{"node2"}, m.peersStarting())

	m.instMonitor["node2"] = instance.Monitor{State: instance.MonitorStateIdle}
	assert.Empty(t, m.peersStarting(), "its monitor is out of init")

	delete(m.instMonitor, "node2")
	m.servedAt["node2"] = time.Now().Add(-servedStartingTimeout)
	assert.Empty(t, m.peersStarting(), "served too long ago")
}

// A volume purged waits for the instance of the service using it to be
// deleted, not only unprovisioned: purged before, the volume was gone with
// the configuration of the service naming it still there (qatests
// 512.07.3). A service whose purge failed holds nothing.
func TestAPurgedVolumeWaitsForItsChildDeleted(t *testing.T) {
	child := naming.Path{Namespace: "c512", Kind: naming.KindSvc, Name: "nfs"}
	relation := child.String() + "@node1"
	t.Cleanup(func() {
		instance.StatusData.Unset(child, "node1")
		instance.MonitorData.Unset(child, "node1")
	})
	instance.StatusData.Set(child, "node1", &instance.Status{Avail: status.Down, Provisioned: provisioned.False})
	instance.MonitorData.Set(child, "node1", &instance.Monitor{GlobalExpect: instance.MonitorGlobalExpectPurged, State: instance.MonitorStateDeleteProgress})

	m := newClearTestManager(&pubSpy{})
	m.state.GlobalExpect = instance.MonitorGlobalExpectPurged
	m.state.Children = map[string]status.T{relation: status.Down}
	assert.True(t, m.setWaitChildren(), "the service is unprovisioned, and being deleted")

	m.state.GlobalExpect = instance.MonitorGlobalExpectUnprovisioned
	assert.False(t, m.setWaitChildren(), "an unprovision waits for the unprovision only")

	m.state.GlobalExpect = instance.MonitorGlobalExpectPurged
	instance.MonitorData.Set(child, "node1", &instance.Monitor{GlobalExpect: instance.MonitorGlobalExpectPurged, State: instance.MonitorStatePurgeFailed})
	assert.False(t, m.setWaitChildren(), "its purge failed")

	instance.MonitorData.Set(child, "node1", &instance.Monitor{GlobalExpect: instance.MonitorGlobalExpectPurged, State: instance.MonitorStateDeleteProgress})
	instance.StatusData.Unset(child, "node1")
	assert.False(t, m.setWaitChildren(), "its instance is gone")
}

// A child the configuration of the volume no longer lists is kept while its
// instance is purged or deleted: the service purged unclaims the volume as
// it unprovisions, before its instance is gone, and the purge of the volume
// went on at once (qatests 512.07.2). A parent, or a child gone or whose
// purge failed, is dropped as before.
func TestAnUnclaimingChildBeingDeletedIsKept(t *testing.T) {
	child := naming.Path{Namespace: "c512", Kind: naming.KindSvc, Name: "nfs2"}
	relation := child.String() + "@node1"
	t.Cleanup(func() {
		instance.StatusData.Unset(child, "node1")
		instance.MonitorData.Unset(child, "node1")
	})
	assert.Empty(t, keepsUnconfiguredRelation("Child", relation), "no instance")

	instance.StatusData.Set(child, "node1", &instance.Status{Avail: status.Down, Provisioned: provisioned.False})
	instance.MonitorData.Set(child, "node1", &instance.Monitor{GlobalExpect: instance.MonitorGlobalExpectPurged, State: instance.MonitorStateUnprovisionSuccess})
	assert.Contains(t, keepsUnconfiguredRelation("Child", relation), "being deleted")
	assert.Empty(t, keepsUnconfiguredRelation("Parent", relation), "a parent")
	assert.Empty(t, keepsUnconfiguredRelation("Child", child.String()), "an object relation")

	m := newClearTestManager(&pubSpy{})
	m.state.GlobalExpect = instance.MonitorGlobalExpectPurged
	m.state.Children = map[string]status.T{relation: status.Down}
	assert.True(t, m.setWaitChildren(), "the kept child is waited for")

	instance.MonitorData.Set(child, "node1", &instance.Monitor{GlobalExpect: instance.MonitorGlobalExpectPurged, State: instance.MonitorStatePurgeFailed})
	assert.Empty(t, keepsUnconfiguredRelation("Child", relation), "its purge failed")

	instance.MonitorData.Set(child, "node1", &instance.Monitor{GlobalExpect: instance.MonitorGlobalExpectPurged, State: instance.MonitorStateDeleteProgress})
	instance.StatusData.Unset(child, "node1")
	assert.Empty(t, keepsUnconfiguredRelation("Child", relation), "its instance is gone")
	assert.False(t, m.setWaitChildren())
}

// A request received as the orchestration before it is done here, its end
// held back while a peer still runs it, is held too: accepted at once, it
// ended the one before early, both running at once.
func TestARequestIsHeldWhileTheEndBeforeIsHeldBack(t *testing.T) {
	pub := &pubSpy{}
	m := newClearTestManager(pub)
	id := uuid.New()
	m.state.OrchestrationID = id
	m.setNextPendingOrchestration()
	m.instMonitor["node2"] = instance.Monitor{OrchestrationID: id}
	m.state.OrchestrationID = uuid.Nil
	m.endOrchestrationWhenPeersCleared()
	require.NotNil(t, m.orchestrationEnding)

	c := stopRequest()
	m.onSetInstanceMonitor(c)
	assert.Nil(t, ended(pub), "the end before is still held back")
	assert.Nil(t, acceptedWith(pub, c.Value.CandidateOrchestrationID))
	assert.Same(t, c, m.heldRequest)

	m.instMonitor["node2"] = instance.Monitor{}
	m.onOrchestrationClearCheck()
	assert.NotNil(t, ended(pub), "node2 cleared it")
	assert.NotNil(t, acceptedWith(pub, c.Value.CandidateOrchestrationID), "then the request is taken on")
}

// A peer served the config, its monitor seen started, no longer counts as
// starting once its monitor is gone, as its instance deleted by a purge:
// the leader waited for it until the served mark expired, and with nothing
// to look at the orchestration again, until an abort.
func TestAPeerServedThenStartedThenDeletedIsNotStarting(t *testing.T) {
	m := newClearTestManager(&pubSpy{})
	m.scopeNodes = []string{"node1", "node2"}
	m.nodeStatus = map[string]node.Status{"node2": {}}
	m.onInstanceConfigServed(&msgbus.InstanceConfigServed{Path: m.path, Node: "node2"})
	m.instMonitor["node2"] = instance.Monitor{State: instance.MonitorStateIdle}
	assert.Empty(t, m.peersStarting())
	delete(m.instMonitor, "node2")
	assert.Empty(t, m.peersStarting(), "its instance deleted, not starting")
}

// The timer of a served mark expiring looks at the orchestration again: a
// peer served the config, its instance deleted before its monitor was seen
// started, held a delete for good, the expired mark deleted before the
// timer looked whether one was left (qatests 203.03).
func TestAServedMarkExpiringLooksAtTheOrchestrationAgain(t *testing.T) {
	m := newClearTestManager(&pubSpy{})
	m.scopeNodes = []string{"node1", "node2"}
	m.nodeStatus = map[string]node.Status{"node2": {}}
	m.onInstanceConfigServed(&msgbus.InstanceConfigServed{Path: m.path, Node: "node2"})
	assert.Equal(t, []string{"node2"}, m.peersStarting())
	m.servedAt["node2"] = time.Now().Add(-servedStartingTimeout)
	m.delayOrchestrateEnabled = false
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m.ctx = ctx
	m.onOrchestrationClearTimer()
	assert.True(t, m.delayOrchestrateEnabled, "the orchestration is looked at again")
	assert.Empty(t, m.peersStarting())
}

// The leader of a forced unprovision or purge does not wait for the
// retained status of the instance of a node away: it waited for it until the
// maintenance grace period dropped it. Unforced, it waits for a node that
// left after the request was accepted: it releases no shared resources under
// a provisioned instance.
func TestTheLeaderDoesNotWaitForANodeAway(t *testing.T) {
	m := newClearTestManager(&pubSpy{})
	m.nodeMonitor = map[string]node.Monitor{"node2": {State: node.MonitorStateIdle}}
	m.instStatus["node2"] = instance.Status{Avail: status.Down, Provisioned: provisioned.True}
	m.instMonitor["node2"] = instance.Monitor{State: instance.MonitorStateIdle}
	// node1, the local node, leads.
	m.objStatus.Topology = topology.Flex
	m.state.IsLeader = true
	assert.True(t, m.hasNonLeaderProvisioned(), "node2 live and provisioned")

	m.nodeMonitor["node2"] = node.Monitor{State: node.MonitorStateMaintenance}
	assert.True(t, m.hasNonLeaderProvisioned(), "node2 left after the request: waited for, unforced")

	m.state.GlobalExpectOptions = instance.MonitorGlobalExpectOptionsUnprovisioned{Force: true}
	assert.False(t, m.hasNonLeaderProvisioned(), "node2 in maintenance, forced")
	m.state.GlobalExpectOptions = instance.MonitorGlobalExpectOptionsPurged{Force: true}
	assert.False(t, m.hasNonLeaderProvisioned(), "the same for a purge")
}

// abortRequest asks the abort of the orchestration of the object under a new
// orchestration id.
func abortRequest() *msgbus.SetInstanceMonitor {
	aborted := instance.MonitorGlobalExpectAborted
	return &msgbus.SetInstanceMonitor{
		Value: instance.MonitorUpdate{GlobalExpect: &aborted, CandidateOrchestrationID: uuid.New()},
	}
}

// A request received after an abort was accepted, before the pass that
// orchestrates it, is held, then taken on as the abort ends: the abort is
// accepted with nothing left to do but end, on the next pass, and a delete
// asked in between, as right after the abort of an object whose restart had
// already ended failed, was refused as already in progress (qatests 301.08).
func TestARequestIsHeldUntilTheAbortAcceptedEnds(t *testing.T) {
	pub := &pubSpy{}
	m := newClearTestManager(pub)
	m.ctx = context.Background()
	m.updateLimiter = rate.NewLimiter(rate.Inf, 1)
	t.Cleanup(func() { instance.MonitorData.Unset(m.path, m.localhost) })
	m.waitConvergedOrchestrationMsg = make(map[string]string)
	m.scopeNodes = []string{m.localhost}
	m.nodeStatus = map[string]node.Status{m.localhost: {}}
	m.nodeMonitor = map[string]node.Monitor{m.localhost: {State: node.MonitorStateIdle}}
	m.instStatus[m.localhost] = instance.Status{Avail: status.Down, Provisioned: provisioned.True}
	// The restart ended failed: no orchestration is left, the failure
	// lingers.
	m.state.State = instance.MonitorStateStartFailure

	abort := abortRequest()
	m.onSetInstanceMonitor(abort)
	require.NotNil(t, acceptedWith(pub, abort.Value.CandidateOrchestrationID))
	require.Equal(t, abort.Value.CandidateOrchestrationID, m.state.OrchestrationID)
	require.False(t, m.state.OrchestrationIsDone, "the abort is orchestrated on the next pass")

	c := stopRequest()
	m.onSetInstanceMonitor(c)
	assert.Nil(t, refusedWith(pub, c.Value.CandidateOrchestrationID), "held, not refused")
	assert.Nil(t, acceptedWith(pub, c.Value.CandidateOrchestrationID))
	require.Same(t, c, m.heldRequest)

	// The pass the abort is orchestrated on, and ends on.
	m.onDelayTimer()
	e := ended(pub)
	require.NotNil(t, e, "the abort ends")
	assert.Equal(t, abort.Value.CandidateOrchestrationID.String(), e.ID)
	assert.Nil(t, m.heldRequest)
	assert.NotNil(t, acceptedWith(pub, c.Value.CandidateOrchestrationID), "then the request is taken on")
	assert.Equal(t, c.Value.CandidateOrchestrationID, m.state.OrchestrationID)
	assert.Equal(t, instance.MonitorGlobalExpectStopped, m.state.GlobalExpect)
}

// A request held for an abort that does not end, as one a peer has not
// adopted, is refused as already in progress after the timeout.
func TestARequestHeldForAnAbortIsRefusedOnTimeout(t *testing.T) {
	pub := &pubSpy{}
	m := newClearTestManager(pub)
	m.onSetInstanceMonitor(abortRequest())
	c := stopRequest()
	m.onSetInstanceMonitor(c)
	require.Same(t, c, m.heldRequest)
	m.heldRequestSince = time.Now().Add(-heldRequestTimeout)
	m.onOrchestrationClearCheck()
	r := refusedWith(pub, c.Value.CandidateOrchestrationID)
	require.NotNil(t, r)
	assert.Contains(t, r.Reason, "already in progress")
	assert.Nil(t, m.heldRequest)
}

// An abort with nothing to abort, as one coming after a restart that ended
// failed, leaves the failure where it is: an abort is no clear, and the
// start failed of the restart was erased by it. Nor does that failure, not
// one of the abort, fail the abort.
func TestAnAbortWithNothingToAbortLeavesTheFailure(t *testing.T) {
	pub := &pubSpy{}
	m := newClearTestManager(pub)
	m.ctx = context.Background()
	m.updateLimiter = rate.NewLimiter(rate.Inf, 1)
	t.Cleanup(func() { instance.MonitorData.Unset(m.path, m.localhost) })
	m.waitConvergedOrchestrationMsg = make(map[string]string)
	m.scopeNodes = []string{m.localhost}
	m.nodeStatus = map[string]node.Status{m.localhost: {}}
	m.nodeMonitor = map[string]node.Monitor{m.localhost: {State: node.MonitorStateIdle}}
	m.instStatus[m.localhost] = instance.Status{Avail: status.Down, Provisioned: provisioned.True}
	m.state.State = instance.MonitorStateStartFailure

	abort := abortRequest()
	m.onSetInstanceMonitor(abort)
	require.NotNil(t, acceptedWith(pub, abort.Value.CandidateOrchestrationID))
	assert.Equal(t, instance.MonitorStateStartFailure, m.state.State, "the failure stays as the abort is accepted")

	m.onDelayTimer()
	e := ended(pub)
	require.NotNil(t, e, "the abort ends")
	assert.False(t, e.Failed, "the failure is not one of the abort: %s", e.Error)
	assert.Equal(t, instance.MonitorStateStartFailure, m.state.State, "the failure stays once the abort ended")
}

// An abort of an orchestration in progress puts the instance back to idle,
// as before: the failure is the one of the orchestration aborted.
func TestAnAbortOfAnOrchestrationInProgressResetsTheFailure(t *testing.T) {
	pub := &pubSpy{}
	m := newClearTestManager(pub)
	m.state.State = instance.MonitorStateStartFailure
	m.state.OrchestrationID = uuid.New()
	m.state.GlobalExpect = instance.MonitorGlobalExpectStarted
	assert.False(t, m.abortLeavesState(instance.MonitorGlobalExpectAborted))
	m.state.OrchestrationID = uuid.Nil
	assert.True(t, m.abortLeavesState(instance.MonitorGlobalExpectAborted))
	assert.False(t, m.abortLeavesState(instance.MonitorGlobalExpectStopped), "only an abort leaves it")
	m.state.State = instance.MonitorStateWaitParents
	assert.False(t, m.abortLeavesState(instance.MonitorGlobalExpectAborted), "only a failure is left")
}

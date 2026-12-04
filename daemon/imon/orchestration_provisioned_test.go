package imon

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/placement"
	"github.com/opensvc/om3/v3/core/provisioned"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/core/topology"
)

// newProvisionedTestManager returns a manager with a provisioned
// orchestration running on it, and a cancelled context: the decisions are what
// is under test here, not the publishing the daemon tests cover.
func newProvisionedTestManager(state instance.MonitorState) *Manager {
	m := newTestManager(&pubSpy{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m.ctx = ctx
	m.state.State = state
	m.state.GlobalExpect = instance.MonitorGlobalExpectProvisioned
	m.state.OrchestrationID = uuid.New()

	// An object whose resources have nothing to provision, down because the
	// start the orchestration queued did not work.
	m.instStatus[m.localhost] = instance.Status{
		Avail:       status.Down,
		Provisioned: provisioned.NotApplicable,
	}
	return m
}

// A provisioned orchestration provisions what needs provisioning and starts
// what does not, so the start it queues is its own work and a failed one ends
// it.
//
// This used to end only on a provision failure. An object whose every
// resource reports its provisioned state as n/a is never provisioned, only
// started, so a start that failed left the orchestration running with nothing
// left to run it: the instance monitor does not retry a failed action, and
// `om <path> provision --wait` waited out its whole timeout on an object that
// had already given up.
func TestAProvisionedOrchestrationEndsOnAStartFailure(t *testing.T) {
	m := newProvisionedTestManager(instance.MonitorStateStartFailure)

	require.True(t, m.provisionedClearIfReached(), "the orchestration must end")
	require.True(t, m.state.OrchestrationIsDone, "the orchestration must be marked done")
	require.Equal(t, instance.MonitorStateStartFailure, m.state.State,
		"the failure must linger, so an operator can see what failed")
}

// The same, on the node of an object whose peers are still idle: the local
// instance gave up, and says so, whatever the others end up doing.
func TestAProvisionedOrchestrationEndsOnAStartFailureWithIdlePeers(t *testing.T) {
	m := newProvisionedTestManager(instance.MonitorStateStartFailure)
	m.instMonitor["node2"] = instance.Monitor{State: instance.MonitorStateIdle}
	m.instStatus["node2"] = instance.Status{
		Avail:       status.Down,
		Provisioned: provisioned.NotApplicable,
	}

	require.True(t, m.provisionedClearIfReached(), "the orchestration must end")
	require.True(t, m.state.OrchestrationIsDone, "the orchestration must be marked done")
}

// A start action can fail and leave the instance up anyway, a timeout on an
// object whose resources did come up being the plain case. The orchestration
// asked for a started instance and has one, so it succeeds and clears the
// start failure, rather than reporting a failure for an object that is
// running. This is what the started orchestration does in
// startedFromStartFailed.
func TestAProvisionedOrchestrationSucceedsOnAStartFailureOfAnUpInstance(t *testing.T) {
	m := newProvisionedTestManager(instance.MonitorStateStartFailure)
	m.instStatus[m.localhost] = instance.Status{
		Avail:       status.Up,
		Provisioned: provisioned.NotApplicable,
	}
	m.objStatus.Avail = status.Up
	m.objStatus.Topology = topology.Failover
	m.state.IsLeader = true

	require.True(t, m.provisionedClearIfReached(), "the orchestration must end")
	require.True(t, m.state.OrchestrationIsDone, "the orchestration must be marked done")
	require.Equal(t, instance.MonitorStateIdle, m.state.State,
		"the start failure must be cleared: the instance is up")
}

// A provision failure ends it as it always did.
func TestAProvisionedOrchestrationEndsOnAProvisionFailure(t *testing.T) {
	m := newProvisionedTestManager(instance.MonitorStateProvisionFailure)

	require.True(t, m.provisionedClearIfReached(), "the orchestration must end")
	require.True(t, m.state.OrchestrationIsDone, "the orchestration must be marked done")
}

// Nothing ends it while the instance is merely down and idle: that is the
// state the orchestration is there to act on, by queueing the start.
func TestAProvisionedOrchestrationRunsOnWhileTheInstanceIsIdle(t *testing.T) {
	m := newProvisionedTestManager(instance.MonitorStateIdle)

	require.False(t, m.provisionedClearIfReached(), "the orchestration must run on")
	require.False(t, m.state.OrchestrationIsDone, "the orchestration must not be marked done")
}

// The leader provisions once every peer checked what the object would take on
// its node, whether the peer waits for it, went past its check, or is done:
// a peer whose leader instance needs no provision does not wait for it.
func TestTheLeaderCountsAPeerDoneWithTheOrchestrationAsPreflighted(t *testing.T) {
	m := newProvisionedTestManager(instance.MonitorStatePreflightSuccess)
	peer := func(state instance.MonitorState, id uuid.UUID, done bool) {
		m.instMonitor["node2"] = instance.Monitor{State: state, OrchestrationID: id, OrchestrationIsDone: done}
	}
	peer(instance.MonitorStatePreflightProgress, m.state.OrchestrationID, false)
	require.False(t, m.arePeersPreflighted(), "checking")
	peer(instance.MonitorStateWaitLeader, m.state.OrchestrationID, false)
	require.True(t, m.arePeersPreflighted(), "waiting for the leader")
	peer(instance.MonitorStateStartSuccess, m.state.OrchestrationID, false)
	require.True(t, m.arePeersPreflighted(), "past its check")
	peer(instance.MonitorStateIdle, m.state.OrchestrationID, true)
	require.True(t, m.arePeersPreflighted(), "done with the orchestration")
	peer(instance.MonitorStateIdle, uuid.New(), true)
	require.False(t, m.arePeersPreflighted(), "done with another orchestration")
	peer(instance.MonitorStateIdle, m.state.OrchestrationID, false)
	require.False(t, m.arePeersPreflighted(), "not started yet")
}

// The leader of a provision of an object whose instance is n/a once
// provisioned, as one of a directory, is no leader candidate once done, and a
// node waiting for it may become the leader: it provisions as a follower,
// the leader it waited for done, rather than wait for itself.
func TestANodeWaitingForTheLeaderProvisionsWhenTheLeadershipMovedToIt(t *testing.T) {
	m := newProvisionedTestManager(instance.MonitorStateWaitLeader)
	m.state.IsLeader = true
	m.leaderWaited = leaderWaited{node: "node2", orchestrationID: m.state.OrchestrationID}
	m.instStatus[m.localhost] = instance.Status{Avail: status.Down, Provisioned: provisioned.False}
	m.instMonitor["node2"] = instance.Monitor{State: instance.MonitorStateStartProgress, OrchestrationID: m.state.OrchestrationID}
	m.instStatus["node2"] = instance.Status{Avail: status.NotApplicable, Provisioned: provisioned.False}
	require.False(t, m.hasLeaderProvisioned(), "the former leader not done yet")

	m.instMonitor["node2"] = instance.Monitor{
		State:               instance.MonitorStateIdle,
		OrchestrationID:     m.state.OrchestrationID,
		OrchestrationIsDone: true,
	}
	m.instStatus["node2"] = instance.Status{Avail: status.NotApplicable, Provisioned: provisioned.True}
	require.True(t, m.hasLeaderProvisioned(), "the former leader done, provisioned")

	m.instMonitor["node2"] = instance.Monitor{
		State:               instance.MonitorStateIdle,
		OrchestrationID:     uuid.New(),
		OrchestrationIsDone: true,
	}
	require.False(t, m.hasLeaderProvisioned(), "done with another orchestration")

	m.leaderWaited = leaderWaited{node: "node2", orchestrationID: uuid.New()}
	m.instMonitor["node2"] = instance.Monitor{
		State:               instance.MonitorStateIdle,
		OrchestrationID:     m.state.OrchestrationID,
		OrchestrationIsDone: true,
	}
	require.False(t, m.hasLeaderProvisioned(), "waited for in another orchestration")
}

// A peer done with the orchestration other than the leader waited for, as one
// already provisioned when it began, tells nothing of the leader: a node
// waiting for it waits on, whether the leader provisions, lost the leadership
// while provisioning, or failed.
func TestANodeWaitingForTheLeaderWaitsForTheLeaderItWaitedFor(t *testing.T) {
	m := newProvisionedTestManager(instance.MonitorStateWaitLeader)
	m.leaderWaited = leaderWaited{node: "node3", orchestrationID: m.state.OrchestrationID}
	m.instStatus[m.localhost] = instance.Status{Avail: status.Down, Provisioned: provisioned.False}
	m.instMonitor["node2"] = instance.Monitor{
		State:               instance.MonitorStateIdle,
		OrchestrationID:     m.state.OrchestrationID,
		OrchestrationIsDone: true,
	}
	m.instStatus["node2"] = instance.Status{Avail: status.Down, Provisioned: provisioned.True}
	m.instMonitor["node3"] = instance.Monitor{
		State:           instance.MonitorStateProvisionProgress,
		OrchestrationID: m.state.OrchestrationID,
		IsLeader:        true,
	}
	m.instStatus["node3"] = instance.Status{Avail: status.Down, Provisioned: provisioned.False}
	require.Equal(t, "node3", m.provisioningLeader())
	require.False(t, m.hasLeaderProvisioned(), "the leader provisioning")

	// The leader lost the leadership while provisioning, to the local node.
	m.instMonitor["node3"] = instance.Monitor{
		State:           instance.MonitorStateProvisionProgress,
		OrchestrationID: m.state.OrchestrationID,
	}
	m.state.IsLeader = true
	require.Equal(t, m.localhost, m.provisioningLeader())
	require.False(t, m.hasLeaderProvisioned(), "the former leader provisioning")
	require.False(t, m.hasLeaderProvisionedFailed(), "the former leader provisioning")

	m.instMonitor["node3"] = instance.Monitor{
		State:           instance.MonitorStateProvisionFailure,
		OrchestrationID: m.state.OrchestrationID,
	}
	require.False(t, m.hasLeaderProvisioned(), "the former leader failed")
	require.True(t, m.hasLeaderProvisionedFailed(), "the former leader failed")
}

// A flex object of no target, as a volume its children start, has no leader:
// the first candidate of the placement leads its provision. A node waiting for
// the leader used to wait for none, for ever, after the instances already
// provisioned were done with the orchestration.
func TestAFlexObjectWithNoLeaderIsProvisionedFromTheFirstCandidate(t *testing.T) {
	m := newProvisionedTestManager(instance.MonitorStateWaitLeader)
	m.objStatus.Topology = topology.Flex
	m.objStatus.PlacementPolicy = placement.NodesOrder
	m.scopeNodes = []string{"node2", "node3", "node1"}
	m.instStatus[m.localhost] = instance.Status{Avail: status.Down, Provisioned: provisioned.False}
	for _, node := range []string{"node2", "node3"} {
		m.instMonitor[node] = instance.Monitor{
			State:               instance.MonitorStateIdle,
			OrchestrationID:     m.state.OrchestrationID,
			OrchestrationIsDone: true,
		}
		m.instStatus[node] = instance.Status{Avail: status.Up, Provisioned: provisioned.True}
	}
	require.Empty(t, m.leaders(), "a flex target of 0")
	require.Equal(t, "node2", m.provisioningLeader(), "the first of the placement")
	require.False(t, m.isProvisioningLeader())
	require.True(t, m.hasLeaderProvisioned(), "the instances provisioned before the orchestration")

	// Provisioned nowhere, the first candidate leads.
	m.scopeNodes = []string{"node1", "node2", "node3"}
	for _, node := range []string{"node2", "node3"} {
		m.instStatus[node] = instance.Status{Avail: status.Down, Provisioned: provisioned.False}
		m.instMonitor[node] = instance.Monitor{State: instance.MonitorStateWaitLeader, OrchestrationID: m.state.OrchestrationID}
	}
	require.Equal(t, m.localhost, m.provisioningLeader())
	require.True(t, m.isProvisioningLeader())
}

// The unprovision of a flex object no node leads is led by the node that
// leads its provision, the first candidate of the placement: every node tells
// the leader from the non-leaders by that rule, so the leader waits for the
// other instances, and not for itself.
func TestAFlexObjectWithNoLeaderIsUnprovisionedLastByTheFirstCandidate(t *testing.T) {
	m := newProvisionedTestManager(instance.MonitorStateIdle)
	m.objStatus.Topology = topology.Flex
	m.objStatus.PlacementPolicy = placement.NodesOrder
	m.scopeNodes = []string{m.localhost, "node2"}
	m.instStatus[m.localhost] = instance.Status{Avail: status.Down, Provisioned: provisioned.True}
	m.instStatus["node2"] = instance.Status{Avail: status.Down, Provisioned: provisioned.True}
	m.instMonitor["node2"] = instance.Monitor{State: instance.MonitorStateIdle, OrchestrationID: m.state.OrchestrationID}
	require.Empty(t, m.leaders(), "a flex target of 0")
	require.Equal(t, m.localhost, m.provisioningLeader(), "the first of the placement")

	require.True(t, m.isUnprovisionLeader())
	require.True(t, m.isUnprovisionLeaderNode(m.localhost), "the leader by the rule it leads by")
	require.False(t, m.isUnprovisionLeaderNode("node2"))
	require.True(t, m.hasNonLeaderProvisioned(), "node2 is still to unprovision")

	m.instStatus["node2"] = instance.Status{Avail: status.Down, Provisioned: provisioned.False}
	require.False(t, m.hasNonLeaderProvisioned(), "the leader does not wait for itself")
}

// With every instance failed to start, no instance is a candidate to run the
// object, but one still leads its provision and its unprovision: the first
// of the placement among every instance. Without it, the shared resources,
// which only the leader unprovisions, would outlive a purge.
func TestTheFirstInstanceOfThePlacementLeadsWhenNoneIsACandidate(t *testing.T) {
	m := newProvisionedTestManager(instance.MonitorStateStartFailure)
	m.objStatus.PlacementPolicy = placement.NodesOrder
	m.scopeNodes = []string{m.localhost, "node2"}
	m.instStatus[m.localhost] = instance.Status{Avail: status.Down, Provisioned: provisioned.True}
	m.instStatus["node2"] = instance.Status{Avail: status.Down, Provisioned: provisioned.True}
	m.instMonitor["node2"] = instance.Monitor{State: instance.MonitorStateStartFailure, OrchestrationID: m.state.OrchestrationID}
	require.Empty(t, m.leaderCandidates(), "every instance failed to start")

	require.Equal(t, m.localhost, m.provisioningLeader())
	require.True(t, m.isUnprovisionLeader())
	require.False(t, m.isUnprovisionLeaderNode("node2"))

	m.scopeNodes = []string{"node2", m.localhost}
	require.Equal(t, "node2", m.provisioningLeader(), "the placement decides")
	require.False(t, m.isUnprovisionLeader())
}

// queuedActions records the states of the actions the manager queues from
// now on.
func queuedActions(t *testing.T) *[]instance.MonitorState {
	t.Helper()
	queued := make([]instance.MonitorState, 0)
	testQueueAction = func(newState, _, _ instance.MonitorState) {
		queued = append(queued, newState)
	}
	t.Cleanup(func() { testQueueAction = nil })
	return &queued
}

// A provision of a frozen instance leaves it frozen, the frozen flag is the
// operator's, and ends once started or provisioned. It used to unfreeze the
// instance, then go back to idle and check again what its start made: a
// shared container of the object was found held, and the orchestration
// failed with the instance up.
func TestAProvisionLeavesAFrozenInstanceFrozen(t *testing.T) {
	for _, state := range []instance.MonitorState{instance.MonitorStateStartSuccess, instance.MonitorStateProvisionSuccess} {
		t.Run(state.String(), func(t *testing.T) {
			m := newProvisionedTestManager(state)
			frozenAt := time.Now()
			m.instStatus[m.localhost] = instance.Status{Avail: status.Up, Provisioned: provisioned.NotApplicable, FrozenAt: frozenAt}
			queued := queuedActions(t)

			m.orchestrateProvisioned()
			require.Equal(t, instance.MonitorStateIdle, m.state.State)
			require.True(t, m.state.OrchestrationIsDone, "the orchestration must end")
			require.Empty(t, *queued, "nothing must be queued, no unfreeze, no second check")
			require.Equal(t, frozenAt, m.instStatus[m.localhost].FrozenAt)
		})
	}
}

// A provision checks once: the leader checks, starts what needs no
// provision, and is done, frozen or not.
func TestAProvisionChecksOnce(t *testing.T) {
	for _, frozen := range []bool{false, true} {
		t.Run(fmt.Sprintf("frozen=%v", frozen), func(t *testing.T) {
			m := newProvisionedTestManager(instance.MonitorStateIdle)
			m.state.IsLeader = true
			queued := queuedActions(t)

			m.orchestrateProvisioned()
			m.state.State = instance.MonitorStatePreflightSuccess
			m.orchestrateProvisioned()
			st := instance.Status{Avail: status.Up, Provisioned: provisioned.NotApplicable}
			if frozen {
				st.FrozenAt = time.Now()
			}
			m.instStatus[m.localhost] = st
			m.state.State = instance.MonitorStateStartSuccess
			m.orchestrateProvisioned()

			require.Equal(t, []instance.MonitorState{instance.MonitorStatePreflightProgress, instance.MonitorStateStartProgress}, *queued)
			require.True(t, m.state.OrchestrationIsDone)
		})
	}
}

// Only the leader of a provision waits for the parents, as it is the one
// starting: a node whose parent is down, as the parent of a failover object
// is on every node but one, checks and provisions all the same. It used to
// wait for its parents, and the leader for it to have checked, for ever.
func TestANonLeaderDoesNotWaitItsParentsToProvision(t *testing.T) {
	m := newProvisionedTestManager(instance.MonitorStateIdle)
	m.instMonitor["node2"] = instance.Monitor{IsLeader: true, OrchestrationID: m.state.OrchestrationID}
	m.state.Parents = map[string]status.T{"parent@node1": status.Down}
	queued := queuedActions(t)

	m.orchestrateProvisioned()
	require.NotEqual(t, instance.MonitorStateWaitParents, m.state.State)
	require.Equal(t, []instance.MonitorState{instance.MonitorStatePreflightProgress}, *queued)
}

// The leader of a provision waits for its parents before it checks, and goes
// on once they are up.
func TestTheLeaderWaitsItsParentsToProvision(t *testing.T) {
	m := newProvisionedTestManager(instance.MonitorStateIdle)
	m.state.IsLeader = true
	m.state.Parents = map[string]status.T{"parent@node1": status.Down}
	queued := queuedActions(t)

	m.orchestrateProvisioned()
	require.Equal(t, instance.MonitorStateWaitParents, m.state.State)
	require.Empty(t, *queued)

	m.state.Parents["parent@node1"] = status.Up
	m.orchestrateProvisioned()
	require.Equal(t, instance.MonitorStateIdle, m.state.State)
	m.orchestrateProvisioned()
	require.Equal(t, []instance.MonitorState{instance.MonitorStatePreflightProgress}, *queued)
}

// A node waiting for its parents as the leader of a provision stops waiting
// once the leadership moved to another node, its parents down or not.
func TestANodeWaitingParentsStopsWaitingWhenTheLeadershipMoved(t *testing.T) {
	m := newProvisionedTestManager(instance.MonitorStateWaitParents)
	m.state.Parents = map[string]status.T{"parent@node1": status.Down}
	m.instMonitor["node2"] = instance.Monitor{IsLeader: true, OrchestrationID: m.state.OrchestrationID}
	queued := queuedActions(t)

	m.orchestrateProvisioned()
	require.Equal(t, instance.MonitorStateIdle, m.state.State)
	m.orchestrateProvisioned()
	require.Equal(t, []instance.MonitorState{instance.MonitorStatePreflightProgress}, *queued)
}

// newParentsTestManager returns the manager of node1 for a failover child,
// "parents = parent@{nodename}", provisioned nowhere on node1 and node2,
// node1 leading the placement, with the parent of each node of the given
// status.
func newParentsTestManager(state instance.MonitorState, parent1, parent2 status.T) *Manager {
	m := newProvisionedTestManager(state)
	m.objStatus.Topology = topology.Failover
	m.objStatus.PlacementPolicy = placement.NodesOrder
	m.scopeNodes = []string{"node1", "node2"}
	m.state.IsLeader = true
	m.state.Parents = map[string]status.T{"parent@node1": parent1}
	m.instStatus["node1"] = instance.Status{Avail: status.Down, Provisioned: provisioned.False}
	m.instStatus["node2"] = instance.Status{Avail: status.Down, Provisioned: provisioned.False}
	m.instMonitor["node2"] = instance.Monitor{
		State:           instance.MonitorStateIdle,
		OrchestrationID: m.state.OrchestrationID,
		Parents:         map[string]status.T{"parent@node2": parent2},
	}
	return m
}

// A failover child whose parent runs on the second node of the placement is
// provisioned from that node: it is the one able to start it. The first node,
// its parent down by design, provisions with no wait. The leader used to be
// the first node, waiting for ever for a parent never to start there.
func TestAProvisionIsLedFromTheNodeWhoseParentsAreUp(t *testing.T) {
	m := newParentsTestManager(instance.MonitorStateIdle, status.Down, status.Up)
	queued := queuedActions(t)

	require.Equal(t, "node2", m.provisioningLeader())
	require.False(t, m.isProvisioningLeader())
	m.orchestrateProvisioned()
	require.NotEqual(t, instance.MonitorStateWaitParents, m.state.State)
	require.Equal(t, []instance.MonitorState{instance.MonitorStatePreflightProgress}, *queued)
}

// The same, seen from the node whose parent is up: it leads, and checks with
// no wait.
func TestTheNodeWhoseParentsAreUpLeadsTheProvision(t *testing.T) {
	m := newParentsTestManager(instance.MonitorStateIdle, status.Up, status.Down)
	m.localhost = "node2"
	m.state.IsLeader = false
	m.state.Parents = map[string]status.T{"parent@node2": status.Up}
	m.instMonitor = map[string]instance.Monitor{"node1": {
		State:           instance.MonitorStateIdle,
		OrchestrationID: m.state.OrchestrationID,
		IsLeader:        true,
		Parents:         map[string]status.T{"parent@node1": status.Down},
	}}
	queued := queuedActions(t)

	require.Equal(t, "node2", m.provisioningLeader())
	require.True(t, m.isProvisioningLeader())
	m.orchestrateProvisioned()
	require.Equal(t, []instance.MonitorState{instance.MonitorStatePreflightProgress}, *queued)
}

// The placement leader keeps a provision when its parents are up, and when
// no node has its parents up, in which case it waits for them.
func TestThePlacementLeaderKeepsTheProvision(t *testing.T) {
	m := newParentsTestManager(instance.MonitorStateIdle, status.Up, status.Up)
	require.Equal(t, "node1", m.provisioningLeader(), "its parents are up")

	m = newParentsTestManager(instance.MonitorStateIdle, status.Down, status.Down)
	queued := queuedActions(t)
	require.Equal(t, "node1", m.provisioningLeader(), "no node has its parents up")
	m.orchestrateProvisioned()
	require.Equal(t, instance.MonitorStateWaitParents, m.state.State)
	require.Empty(t, *queued)
}

// A placement leader waiting for its parents hands the provision over to the
// node whose parent came up, and checks with no wait.
func TestTheProvisionMovesToTheNodeWhoseParentCameUp(t *testing.T) {
	m := newParentsTestManager(instance.MonitorStateWaitParents, status.Down, status.Down)
	queued := queuedActions(t)
	m.orchestrateProvisioned()
	require.Equal(t, instance.MonitorStateWaitParents, m.state.State)

	instMon := m.instMonitor["node2"]
	instMon.Parents = map[string]status.T{"parent@node2": status.Up}
	m.instMonitor["node2"] = instMon
	m.orchestrateProvisioned()
	require.Equal(t, instance.MonitorStateIdle, m.state.State)
	m.orchestrateProvisioned()
	require.Equal(t, []instance.MonitorState{instance.MonitorStatePreflightProgress}, *queued)
}

// A peer whose parents are not known yet is not taken for one whose parents
// are up.
func TestAPeerOfUnknownParentsDoesNotLeadTheProvision(t *testing.T) {
	m := newParentsTestManager(instance.MonitorStateIdle, status.Down, status.Up)
	instMon := m.instMonitor["node2"]
	instMon.Parents = nil
	m.instMonitor["node2"] = instMon
	require.Equal(t, "node1", m.provisioningLeader())
}

// The parents gate the start a provision does, not an unprovision: its
// leader stays the placement leader.
func TestTheParentsDoNotMoveTheUnprovisionLeader(t *testing.T) {
	m := newParentsTestManager(instance.MonitorStateIdle, status.Down, status.Up)
	m.state.GlobalExpect = instance.MonitorGlobalExpectUnprovisioned
	require.Equal(t, "node1", m.provisioningLeader())
}

// A node waiting for the leader whose parents were down leads once a parent
// of its own came up and the former leader, back to its check, waits for it
// in turn: it provisions as the leader. It used to wait for the former
// leader to be done, which waited for it: the orchestration never ended.
func TestTheWaiterLeadsWhenTheFormerLeaderGaveUp(t *testing.T) {
	m := newParentsTestManager(instance.MonitorStateWaitLeader, status.Up, status.Down)
	m.localhost = "node2"
	m.state.IsLeader = false
	m.state.Parents = map[string]status.T{"parent@node2": status.Up}
	m.leaderWaited = leaderWaited{node: "node1", orchestrationID: m.state.OrchestrationID}
	m.instStatus = map[string]instance.Status{
		"node1": {Avail: status.Down, Provisioned: provisioned.False},
		"node2": {Avail: status.Down, Provisioned: provisioned.False},
	}
	m.instMonitor = map[string]instance.Monitor{"node1": {
		State:           instance.MonitorStateWaitParents,
		OrchestrationID: m.state.OrchestrationID,
		IsLeader:        true,
		Parents:         map[string]status.T{"parent@node1": status.Down},
	}}
	queued := queuedActions(t)
	require.Equal(t, "node2", m.provisioningLeader())

	m.orchestrateProvisioned()
	require.Empty(t, *queued, "the former leader not checked yet")

	instMon := m.instMonitor["node1"]
	instMon.State = instance.MonitorStateWaitLeader
	m.instMonitor["node1"] = instMon
	m.orchestrateProvisioned()
	require.Equal(t, []instance.MonitorState{instance.MonitorStateProvisionProgress}, *queued, "provisions as the leader")
}

package imon

import (
	"fmt"
	"sort"

	"github.com/google/uuid"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/provisioned"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/core/topology"
)

// provisionedFailureStates are the states the work of a provisioned
// orchestration ends on when it fails.
//
// The orchestration provisions what needs provisioning and starts what does
// not, so a failed start is its own failure, as terminal as a failed
// provision: the instance monitor retries neither, and an orchestration that
// does not end on them never ends.
var provisionedFailureStates = []instance.MonitorState{
	instance.MonitorStateProvisionFailure,
	instance.MonitorStateStartFailure,
	instance.MonitorStateEvicted,
	instance.MonitorStateWaitAffinityFailure,
}

func (t *Manager) orchestrateProvisioned() {
	switch t.state.State {
	case instance.MonitorStateIdle,
		instance.MonitorStateStopFailure,
		instance.MonitorStateUnprovisionFailure:
		t.provisionedFromIdle()
	case instance.MonitorStateStartSuccess:
		t.provisionedFromProvisioned()
	case instance.MonitorStateProvisionSuccess:
		t.provisionedFromProvisioned()
	case instance.MonitorStatePreflightSuccess:
		t.provisionedFromPreflighted()
	case instance.MonitorStateWaitLeader:
		t.provisionedFromWaitLeader()
	case instance.MonitorStateProvisionFailure:
		t.provisionedFromProvisionFailed()
	case instance.MonitorStateStartFailure, instance.MonitorStateEvicted:
		t.provisionedFromProvisionFailed()
	case instance.MonitorStateWaitParents:
		t.provisionedFromWaitParents()
	case instance.MonitorStateWaitAffinity:
		t.provisionedFromWaitAffinity()
	case instance.MonitorStateWaitAffinityFailure:
		if t.isWaitAffinityFailureOfOther() {
			// The failure of an orchestration gone: this one starts
			// from idle.
			t.transitionTo(instance.MonitorStateIdle)
			t.provisionedFromIdle()
		} else {
			t.provisionedFromProvisionFailed()
		}
	}
}

// provisionedFromWaitAffinity goes on once a node satisfies the hard
// affinities, the leadership moving there, or as soon as the node no longer
// leads the provision.
func (t *Manager) provisionedFromWaitAffinity() {
	if !t.isProvisioningLeader() {
		t.log.Infof("stop waiting affinity: not the provisioning leader")
		t.stopWaitAffinityTimer()
		t.transitionTo(instance.MonitorStateIdle)
		return
	}
	if t.waitsAffinityToProvision() {
		return
	}
	t.transitionTo(instance.MonitorStateIdle)
}

// waitsAffinityToProvision has the provisioning leader of a failover object
// wait for an object its hard affinities name to come up, as no candidate of
// the placement satisfies them, and says so.
func (t *Manager) waitsAffinityToProvision() bool {
	if t.objStatus.Topology == topology.Flex {
		return false
	}
	return t.setWaitAffinity(t.leaderCandidates())
}

// provisionedFromProvisioned ends the orchestration once the leader
// provisioned or started the instance, frozen or not: the frozen flag is the
// operator's, a provision does not clear it. Going back to idle would also
// check again what the start of this orchestration made, and refuse a
// shared resource of the object as held.
func (t *Manager) provisionedFromProvisioned() {
	t.doneAndIdle()
}

// provisionedFromWaitParents goes on once the parents are up, or as soon as
// the node no longer leads the provision: only the leader starts, so only it
// waits for the parents.
func (t *Manager) provisionedFromWaitParents() {
	if t.isProvisioningLeader() {
		t.setWaitParents()
		return
	}
	t.log.Infof("stop waiting parents: not the provisioning leader")
	t.state.State = instance.MonitorStateIdle
	t.change = true
}

func (t *Manager) provisionedFromProvisionFailed() {
	if t.provisionedClearIfReached() {
		return
	}
}

func (t *Manager) provisionedFromIdle() {
	// The parents gate the start, which only the leader does: a non-leader
	// checks and provisions with its parent down, as the parent of a
	// failover object is on every node but one, and the leader waits for
	// every node to have checked.
	if t.isProvisioningLeader() && (t.waitsAffinityToProvision() || t.setWaitParents()) {
		return
	}
	// Every node checks, before any provisions or starts, that nothing on
	// it holds what the object would take: the leader would otherwise make
	// what the others would refuse, as a disk, or start what it adopted.
	//
	// The check comes before the orchestration tells it is reached: an
	// instance is found provisioned, and up, when what its resources name
	// exists, as a filesystem mounted on its mount point by something
	// else. What a provision made is not checked again, so an instance
	// its provision made passes, and the orchestration is reached then.
	if !t.provisionedOptions().Adopt {
		t.queueAction(t.crmProvisionPreflight, instance.MonitorStatePreflightProgress, instance.MonitorStatePreflightSuccess, instance.MonitorStateProvisionFailure)
		return
	}
	if t.provisionedClearIfReached() {
		return
	}
	t.provisionedFromChecked()
}

// provisionedFromPreflighted has the leader provision once every node
// checked, and the others wait for the leader. A node whose check failed ends
// the orchestration on every node: nothing is provisioned.
func (t *Manager) provisionedFromPreflighted() {
	if t.provisionedClearIfReached() {
		return
	}
	for node, instMon := range t.instMonitor {
		if node != t.localhost && instMon.State == instance.MonitorStateProvisionFailure {
			t.log.Infof("provision preflight failed on %s: provision nothing", node)
			t.transitionTo(instance.MonitorStateProvisionFailure)
			return
		}
	}
	if t.isProvisioningLeader() && !t.arePeersPreflighted() {
		return
	}
	t.provisionedFromChecked()
}

// arePeersPreflighted says whether every peer instance monitor has checked
// what the object would take on its node: it is past its check in the
// orchestration, or done with it, as a peer is once checked when the leader
// instance needs no provision, which it does not wait for.
func (t *Manager) arePeersPreflighted() bool {
	for node, instMon := range t.instMonitor {
		if node == t.localhost {
			continue
		}
		if instMon.OrchestrationIsDone && instMon.OrchestrationID == t.state.OrchestrationID {
			continue
		}
		if !instMon.State.IsOneOf(
			instance.MonitorStatePreflightSuccess,
			instance.MonitorStateWaitLeader,
			instance.MonitorStateStartProgress,
			instance.MonitorStateStartSuccess,
			instance.MonitorStateProvisionProgress,
			instance.MonitorStateProvisionSuccess,
		) {
			return false
		}
	}
	return true
}

// provisionedOptions returns the options of the provisioned orchestration.
func (t *Manager) provisionedOptions() (options instance.MonitorGlobalExpectOptionsProvisioned) {
	options, _ = t.state.GlobalExpectOptions.(instance.MonitorGlobalExpectOptionsProvisioned)
	return
}

// provisionedFromChecked has the leader provision, or start what needs no
// provision, and the others wait for it.
func (t *Manager) provisionedFromChecked() {
	if !t.isLocalStatusCurrent() {
		return
	}
	if t.isProvisioningLeader() {
		if t.instStatus[t.localhost].Provisioned.IsOneOf(provisioned.NotApplicable, provisioned.True) {
			t.queueAction(t.crmStart, instance.MonitorStateStartProgress, instance.MonitorStateStartSuccess, instance.MonitorStateStartFailure)
		} else {
			t.queueAction(t.crmProvisionLeader, instance.MonitorStateProvisionProgress, instance.MonitorStateProvisionSuccess, instance.MonitorStateProvisionFailure)
		}
		return
	} else {
		t.leaderWaited = leaderWaited{node: t.provisioningLeader(), orchestrationID: t.state.OrchestrationID}
		t.transitionTo(instance.MonitorStateWaitLeader)
	}
}

func (t *Manager) provisionedFromWaitLeader() {
	if t.provisionedClearIfReached() {
		t.transitionTo(instance.MonitorStateIdle)
		return
	}
	if !t.isLocalStatusCurrent() {
		return
	}
	if !t.hasLeaderProvisioned() {
		// The leadership moved to this node while it waited for the
		// former leader, which gave up the provision without making
		// anything, as one waiting for its parents when a parent of
		// this node came up: this node leads now, once every peer
		// checked, the former leader included. Waiting for the former
		// leader to be done would wait for ever, as it waits for this
		// node.
		if t.isProvisioningLeader() && t.formerLeaderGaveUp() && t.arePeersPreflighted() {
			t.log.Infof("lead the provision: the former leader %s gave it up", t.waitedLeader())
			t.provisionedFromChecked()
		}
		return
	}
	if t.instStatus[t.localhost].Provisioned.IsOneOf(provisioned.NotApplicable, provisioned.True) {
		t.queueAction(t.crmStartStandby, instance.MonitorStateStartProgress, instance.MonitorStateStartSuccess, instance.MonitorStateStartFailure)
	} else {
		if t.holdForVolumes() {
			return
		}
		t.queueAction(t.crmProvisionNonLeader, instance.MonitorStateProvisionProgress, instance.MonitorStateProvisionSuccess, instance.MonitorStateProvisionFailure)
	}
	return
}

func (t *Manager) provisionedClearIfReached() bool {
	reached := func(msg string, succeed bool) bool {
		if succeed && t.isStopped() {
			// The object was flagged stopped when it was created, so the
			// daemon would not start it before it could run. It can now, and
			// the operator asking for a provision is asking for that.
			//
			// This used to unfreeze instead, on the freeze the creation had
			// set. Neither the freeze nor the unfreeze were the operator's,
			// and the pair of them left an object running with its failover
			// disabled whenever the second one did not happen.
			t.log.Infof("clear the stopped flag: the instance is provisioned")
			if err := t.unsetStopped(); err != nil {
				t.log.Errorf("clear the stopped flag: %s", err)
			}
		}
		if succeed {
			t.log.Infof("provisioned orchestration reached: %s", msg)
			t.doneAndIdle()
		} else {
			t.log.Infof("provisioned orchestration done: %s", msg)
			t.done()
		}
		if succeed && t.isLocalStarted() {
			t.enableMonitor("instance is now started")
		}
		t.updateIfChange()
		return true
	}

	// failures
	//
	// A start action can fail and leave the instance started anyway, a
	// timeout on an object whose resources did come up being the plain case.
	// The orchestration asked for a started instance and has one, so the
	// success conditions below have precedence, as they did before a start
	// failure ended this orchestration. The started orchestration draws the
	// same line in startedFromStartFailed.
	if t.state.State.IsOneOf(instance.MonitorStateStartFailure) && t.isLocalStarted() {
		t.log.Infof("instance is started, whatever its start reported")
	} else if t.isAllState(provisionedFailureStates...) {
		return reached("all instances failed to provision or start", false)
	} else if t.hasLeaderProvisionedFailed() {
		return reached("leader instance failed to provision or start", false)
	} else if t.state.State.IsOneOf(provisionedFailureStates...) {
		return reached(fmt.Sprintf("instance is %s", t.state.State), false)
	}

	if !t.isStarted() && !t.objStatus.Avail.Is(status.NotApplicable) {
		return false
	}
	if !t.isLocalStatusCurrent() {
		return false
	}

	// succeeds
	if t.instStatus[t.localhost].Provisioned == provisioned.True {
		return reached("instance is provisioned", true)
	} else if t.instStatus[t.localhost].Avail == status.NotApplicable {
		return reached("instance availability is n/a", true)
	} else if t.instStatus[t.localhost].Provisioned == provisioned.NotApplicable {
		if t.isProvisioningLeader() && t.instStatus[t.localhost].Avail.Is(status.Up) {
			return reached("unprovisionable leader instance is up", true)
		} else if !t.isProvisioningLeader() && t.instStatus[t.localhost].Avail.Is(status.Down, status.StandbyUp, status.StandbyUpWithDown, status.StandbyUpWithUp) {
			return reached("unprovisionable leader instance is up", true)
		}
	}
	return false
}

func (t *Manager) leaders() []string {
	l := make([]string, 0)
	for node, instMon := range t.instMonitor {
		if instMon.IsLeader {
			l = append(l, node)
		}
	}
	if t.state.IsLeader {
		l = append(l, t.localhost)
	}
	return l
}

// provisioningLeader returns one of all leaders.
// Select the first in alphalexical order.
//
// A failover object running somewhere is led from where it runs. The leader
// provisions and starts, the others provision and stay down: the placement
// leader, when the object runs elsewhere, would start a second instance of
// it.
//
// A failover object running nowhere is provisioned from where a start
// would start it: the first of the candidates of the placement its hard
// affinities let it start on, its soft affinities preferring some, whose
// parents are up, the leader starting the object, so waiting for its parents,
// and a parent of the node, as "parent@{nodename}" names, being down by
// design where its failover object does not run. The first of these
// candidates keeps the provision when none has its parents up, and waits for
// them. The placement leader keeps it when the hard affinities let the
// object start nowhere yet, and waits for an object they name to come up.
func (t *Manager) provisioningLeader() string {
	if t.objStatus.Topology != topology.Flex {
		if running := t.runningInstances(); len(running) > 0 {
			sort.Strings(running)
			return running[0]
		}
	}
	leader := t.placementProvisioningLeader()
	if t.objStatus.Topology == topology.Flex || t.state.GlobalExpect != instance.MonitorGlobalExpectProvisioned {
		return leader
	}
	if leader == "" {
		return leader
	}
	candidates := t.provisionCandidates()
	for _, node := range candidates {
		if t.areParentsUp(node) {
			return node
		}
	}
	if len(candidates) > 0 {
		return candidates[0]
	}
	return leader
}

// areParentsUp says the parents of the instance of node are up, or of an
// undefined status, as the wait for the parents tells. A peer whose parents
// are not known yet, as one publishing none while the object has parents,
// is not counted up.
func (t *Manager) areParentsUp(node string) bool {
	var parents map[string]status.T
	if node == t.localhost {
		parents = t.state.Parents
	} else if instMon, ok := t.instMonitor[node]; ok {
		parents = instMon.Parents
	} else {
		return false
	}
	if len(parents) == 0 && len(t.state.Parents) > 0 {
		return false
	}
	for _, availStatus := range parents {
		if !availStatus.Is(status.Up, status.Undef) {
			return false
		}
	}
	return true
}

// placementProvisioningLeader returns the leader of the placement, or the
// first candidate of a flex object no node leads.
func (t *Manager) placementProvisioningLeader() string {
	leaders := t.leaders()
	switch len(leaders) {
	case 0:
		// A flex object of no target, as a volume its children start,
		// has no leader: the first candidate of the placement leads the
		// provision, or the nodes waiting for one would wait for ever.
		if candidates := t.leaderCandidates(); len(candidates) > 0 {
			return candidates[0]
		}
		// No candidate, every instance n/a or failed to start: the first
		// of the placement among every instance leads all the same. With
		// no leader, the nodes waiting for one would wait for ever, and
		// no node would unprovision the shared resources, which only the
		// leader does: a purge would leave them behind. Where the object
		// runs is not chosen from these, see leaderCandidates.
		if nodes := t.instanceNodes(); len(nodes) > 0 {
			return t.sortCandidates(nodes)[0]
		}
		return ""
	case 1:
		return leaders[0]
	default:
		sort.StringSlice(leaders).Sort()
		return leaders[0]
	}
}

// instanceNodes returns the nodes of the scope having an instance status.
func (t *Manager) instanceNodes() []string {
	l := make([]string, 0, len(t.scopeNodes))
	for _, node := range t.scopeNodes {
		if _, ok := t.instStatus[node]; ok {
			l = append(l, node)
		}
	}
	return l
}

// runningInstances returns the nodes whose instance is up, or warn.
func (t *Manager) runningInstances() []string {
	l := make([]string, 0)
	for node, instStatus := range t.instStatus {
		if instStatus.Avail.Is(status.Up, status.Warn) {
			l = append(l, node)
		}
	}
	return l
}

func (t *Manager) isProvisioningLeader() bool {
	return t.isProvisioningLeaderNode(t.localhost)
}

// isProvisioningLeaderNode says the instance of node leads the provision, by
// the one rule every node applies to every node: the leaders of a flex
// object, the first candidate of the placement of a flex object no node
// leads, and the provisioning leader of a failover one. A node telling the
// leader apart from the non-leaders by another rule than the one it leads by
// would count itself among the non-leaders, and wait for itself.
func (t *Manager) isProvisioningLeaderNode(node string) bool {
	if t.objStatus.Topology == topology.Flex && len(t.leaders()) > 0 {
		if node == t.localhost {
			return t.state.IsLeader
		}
		return t.instMonitor[node].IsLeader
	}
	return node == t.provisioningLeader()
}

// leaderWaited is the leader of a provision a node waits for, in the
// orchestration of orchestrationID.
type leaderWaited struct {
	node            string
	orchestrationID uuid.UUID
}

// waitedLeader returns the leader the local instance began to wait for in
// the orchestration running, empty when it waits for none.
// formerLeaderGaveUp says the leader the local instance waited for, the
// leadership having moved to the local instance since, gave the provision up
// without making anything: it is in the same orchestration, not done, and
// back to a state of no action, as idle, a wait, or its check.
func (t *Manager) formerLeaderGaveUp() bool {
	waited := t.waitedLeader()
	if waited == "" || waited == t.localhost {
		return false
	}
	instMon, ok := t.instMonitor[waited]
	if !ok || instMon.OrchestrationID != t.state.OrchestrationID || instMon.OrchestrationIsDone {
		return false
	}
	return instMon.State.IsOneOf(
		instance.MonitorStateIdle,
		instance.MonitorStateWaitParents,
		instance.MonitorStateWaitAffinity,
		instance.MonitorStatePreflightProgress,
		instance.MonitorStatePreflightSuccess,
		instance.MonitorStateWaitLeader,
	)
}

func (t *Manager) waitedLeader() string {
	if t.leaderWaited.orchestrationID != t.state.OrchestrationID {
		return ""
	}
	return t.leaderWaited.node
}

// hasLeaderProvisioned says whether the instance leading the provision
// provisioned, so a node waiting for it provisions as a follower.
//
// The leader may change during the orchestration: an instance provisioned
// n/a, as one of a directory, is no leader candidate anymore, and a node
// waiting for the leader became the leader, waiting for itself. The leader
// the node began to wait for did the part of the leader then: it provisioned
// once done with the orchestration, provisioned. A peer done otherwise tells
// nothing of the leader, as one already provisioned when the orchestration
// began.
func (t *Manager) hasLeaderProvisioned() bool {
	leader := t.provisioningLeader()
	if leaderInstanceStatus, ok := t.instStatus[leader]; ok && leaderInstanceStatus.Provisioned.IsOneOf(provisioned.True, provisioned.NotApplicable) {
		return true
	}
	waited := t.waitedLeader()
	if waited == "" || waited == leader || waited == t.localhost {
		return false
	}
	instMon, ok := t.instMonitor[waited]
	if !ok || !instMon.OrchestrationIsDone || instMon.OrchestrationID != t.state.OrchestrationID {
		return false
	}
	return t.instStatus[waited].Provisioned.IsOneOf(provisioned.True, provisioned.NotApplicable)
}

// hasLeaderProvisionedFailed says whether the instance leading the provision
// failed it, or the leader the local instance began to wait for did, the
// leadership having moved from it since.
func (t *Manager) hasLeaderProvisionedFailed() bool {
	leader := t.provisioningLeader()
	if t.instMonitor[leader].State.IsOneOf(provisionedFailureStates...) {
		return true
	}
	waited := t.waitedLeader()
	if waited == "" || waited == leader || waited == t.localhost {
		return false
	}
	instMon, ok := t.instMonitor[waited]
	return ok && instMon.OrchestrationID == t.state.OrchestrationID && instMon.State.IsOneOf(provisionedFailureStates...)
}

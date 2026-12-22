package imon

import (
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/provisioned"
	"github.com/opensvc/om3/v3/core/status"
)

func (t *Manager) isDone() bool {
	select {
	case <-t.ctx.Done():
		return true
	default:
		return false
	}
}

// orchestrate from omon vs global expect
func (t *Manager) orchestrate() {
	if t.isDone() {
		t.log.Tracef("orchestrate return on isDone()")
		return
	}
	if _, ok := t.instStatus[t.localhost]; !ok {
		t.log.Tracef("orchestrate return on no instStatus[o.localhost]")
		return
	}
	if _, ok := t.nodeStatus[t.localhost]; !ok {
		t.log.Tracef("orchestrate return on no nodeStatus[o.localhost]")
		return
	}
	if t.adoptTombstone() {
		// Published before it runs, for the peers to see it.
		return
	}
	if t.isShuttingDownWithNode() {
		// Before the convergence of the global expect and the end of
		// the orchestration, which wait for the peers: the shutdown
		// of the node is decided on this node alone, and the
		// orchestration the instance was in is dropped for it.
		t.orchestrateLocalExpectShutdown()
		t.updateIfChange()
		return
	}
	if !t.isConvergedGlobalExpect() {
		t.log.Tracef("orchestrate return on not isConvergedGlobalExpect")
		return
	}

	switch t.state.GlobalExpect {
	case instance.MonitorGlobalExpectAborted:
		t.orchestrateAborted()
	}

	if t.state.OrchestrationID != uuid.Nil && t.state.OrchestrationIsDone && !t.statusQueued.Load() {
		if t.orchestrationIsDoneOnAll() {
			t.endOrchestration()
		}
		t.log.Tracef("orchestrate return on o.state.OrchestrationID != uuid.Nil && o.state.OrchestrationIsDone")
		return
	}
	if t.isDone() {
		t.log.Tracef("orchestrate return on isDone()")
		return
	}
	switch t.nodeMonitor[t.localhost].State {
	case node.MonitorStateIdle:
		// default orchestrate
	default:
		// A node shutting down runs the local expect shutdown only,
		// which is orchestrated above.
		t.log.Tracef("orchestrate return on nodeMonitor.State: %s", t.nodeMonitor[t.localhost].State)
		return
	}

	if t.statusQueued.Load() {
		// a new orchestrate() call will be fired by the InstanceStatusUpdated at the end of the running status evaluation
		t.log.Tracef("orchestrate return on t.statusQueued")
		return
	}

	if t.holdForFetch() {
		return
	}

	t.clearStoppedFlagOnRequest()

	t.orchestrateResourceRestart()
	if t.isDone() {
		t.log.Tracef("orchestrate return on isDone()")
		return
	}

	switch t.state.GlobalExpect {
	case instance.MonitorGlobalExpectCapped:
		t.orchestrateCapped()
	case instance.MonitorGlobalExpectDeleted:
		t.orchestrateDeleted()
	case instance.MonitorGlobalExpectNone:
		t.orchestrateNone()
	case instance.MonitorGlobalExpectFrozen:
		t.orchestrateFrozen()
	case instance.MonitorGlobalExpectProvisioned:
		t.orchestrateProvisioned()
	case instance.MonitorGlobalExpectPlaced:
		t.orchestratePlaced()
	case instance.MonitorGlobalExpectPlacedAt:
		t.orchestratePlacedAt()
	case instance.MonitorGlobalExpectPurged:
		t.orchestratePurged()
	case instance.MonitorGlobalExpectResized:
		t.orchestrateResized()
	case instance.MonitorGlobalExpectRestarted:
		t.orchestrateRestarted()
	case instance.MonitorGlobalExpectStarted:
		t.orchestrateStarted()
	case instance.MonitorGlobalExpectStopped:
		t.orchestrateStopped()
	case instance.MonitorGlobalExpectUnfrozen:
		t.orchestrateUnfrozen()
	case instance.MonitorGlobalExpectUnprovisioned:
		t.orchestrateUnprovisioned()
	}
	t.updateIfChange()
}

func (t *Manager) isAnyParentWaitingChilren() bool {
	l := make([]string, 0)
	for relation, _ := range t.state.Parents {
		path, err := naming.ParsePath(relation)
		if err != nil {
			t.log.Errorf("%s", err)
			return false
		}
		for nodename, instMon := range instance.MonitorData.GetByPath(path) {
			if instMon.State == instance.MonitorStateWaitChildren {
				l = append(l, fmt.Sprintf("%s@%s", path, nodename))
			}
		}
	}
	if len(l) > 0 {
		t.log.Infof("instances of parents are still waiting for children: %s", strings.Join(l, ","))
		return true
	}
	return false
}

// isParentAvailable says whether a parent of this avail status lets its
// children start: up, n/a as in v2, a parent with nothing to start, as one
// whose only resources are tagged noaction, being as started as it gets, or
// undef, a parent whose status is not known, as one deleted.
func isParentAvailable(availStatus status.T) bool {
	return availStatus.Is(status.Up, status.NotApplicable, status.Undef)
}

func (t *Manager) setWaitParents() bool {
	for relation, availStatus := range t.state.Parents {
		if !isParentAvailable(availStatus) {
			if t.state.State != instance.MonitorStateWaitParents {
				t.log.Infof("wait parents because %s avail status is %s", relation, availStatus)
				t.state.State = instance.MonitorStateWaitParents
				t.change = true
			}
			return true
		}
	}
	if t.state.State == instance.MonitorStateWaitParents {
		t.log.Infof("stop waiting parents")
		t.state.State = instance.MonitorStateIdle
		t.change = true
	}
	return false
}

// setWaitChildren set or reset wait children, return true is state is wait children
//
// A child up is waited for. Unprovisioning, as a purge does, a child instance
// still provisioned on the node is waited for too, down or not, as in v2: it
// may still need the parent to unprovision, as a share needs the mount point
// of its volume.
//
// A child instance provisioned with its unprovision disabled is never
// unprovisioned by an orchestration: the teardown is not waited for, it fails
// with the reason, and true is returned as for a wait, the caller having
// nothing left to do.
//
// The daemon shutdown of the node waits for the local instances of the
// children only, down: see shutdownChildren.
func (t *Manager) setWaitChildren() bool {
	shutting := t.isShuttingDownWithNode()
	teardown := !shutting && slices.Contains([]instance.MonitorGlobalExpect{instance.MonitorGlobalExpectPurged, instance.MonitorGlobalExpectUnprovisioned}, t.state.GlobalExpect)
	children := t.heldChildren()
	if shutting {
		children = t.shutdownChildren(children)
	}
	if teardown {
		if reason := protectedChild(children); reason != "" {
			t.failTeardownHeldByProtectedChild(reason)
			return true
		}
	}
	for relation, availStatus := range children {
		reason := ""
		if !availStatus.Is(status.Down, status.StandbyDown, status.StandbyUp, status.Undef, status.NotApplicable) {
			reason = fmt.Sprintf("avail status is %s", availStatus)
		} else if teardown {
			reason = childInstanceProvisioned(relation)
			if reason == "" && t.state.GlobalExpect == instance.MonitorGlobalExpectPurged {
				reason = childInstanceBeingDeleted(relation)
			}
		}
		if reason != "" {
			if t.state.State != instance.MonitorStateWaitChildren {
				t.log.Infof("wait children because %s %s", relation, reason)
				t.state.State = instance.MonitorStateWaitChildren
				t.change = true
			}
			return true
		}
	}
	if t.state.State == instance.MonitorStateWaitChildren {
		t.log.Infof("no more children to wait")
		t.state.State = instance.MonitorStateIdle
		t.change = true
	}
	return false
}

// endOrchestration is called when orchestration has been reached on all nodes
func (t *Manager) endOrchestration() {
	t.change = true

	t.setOrchestrationVerdict()
	if !t.endWithDeletion {
		// Else the end goes with the InstanceMonitorDeleted event.
		// The end is announced once every peer cleared the orchestration
		// too, for a next request to find none in progress anywhere.
		defer t.endOrchestrationWhenPeersCleared()
	}

	t.clearStateSpokenToPeers()
	t.state.GlobalExpect = instance.MonitorGlobalExpectNone
	t.state.GlobalExpectOptions = nil
	t.state.OrchestrationIsDone = false
	t.state.OrchestrationID = uuid.UUID{}
	t.clearPending()
	t.updateIfChange()
	t.logSetOrchestrationID(uuid.Nil)
	t.resumeIdleAfterOrchestration()
}

// resumeIdleAfterOrchestration puts back to idle, its monitoring on, an
// instance an orchestration left up in a failed state for the end of the
// orchestration to say it failed, as a placement whose stop failed with the
// instance still up (see orchestratePlacedStopFromStopFailure).
func (t *Manager) resumeIdleAfterOrchestration() {
	if !t.idleAfterOrchestration {
		return
	}
	t.idleAfterOrchestration = false
	if t.instStatus[t.localhost].Avail != status.Up {
		return
	}
	t.change = true
	t.state.State = instance.MonitorStateIdle
	t.enableMonitor("orchestration failed with the instance still up")
	t.updateIfChange()
}

// noteDone records the orchestration id the monitor of node is done with.
// The monitor of a peer ignored is not applied: none is recorded of it.
func (t *Manager) noteDone(node string, mon instance.Monitor) {
	if mon.OrchestrationID == uuid.Nil || !mon.OrchestrationIsDone {
		return
	}
	if t.seenDone == nil {
		t.seenDone = make(map[string]uuid.UUID)
	}
	t.seenDone[node] = mon.OrchestrationID
}

// setOrchestrationVerdict says on the end of the orchestration whether it did
// what it was for.
//
// An orchestration ends when every node is done with it, and a node is done
// with it whether it reached what was asked or gave up on it. The states the
// instances ended on are what tells the two apart, and the accepting node
// holds them all, so the verdict is made here rather than left to every
// client to make again from the states it can read.
func (t *Manager) setOrchestrationVerdict() {
	if t.orchestrationPending == nil {
		return
	}
	failures := make([]string, 0)
	for _, nodename := range t.scopeNodes {
		instMon, ok := t.AllInstanceMonitors()[nodename]
		if t.ignoredPeers[nodename] && t.orchestrationPending.GlobalExpect != instance.MonitorGlobalExpectAborted {
			// Not waited for, as its monitor is frozen: the
			// orchestration ended without it, unless it was done before
			// its data was ignored, its monitor maybe cleared since. The
			// abort is all it had to take.
			doneHeld := ok && instMon.OrchestrationIsDone && instMon.OrchestrationID.String() == t.orchestrationPending.ID
			doneSeen := t.seenDone[nodename].String() == t.orchestrationPending.ID
			if !doneHeld && !doneSeen {
				failures = append(failures, fmt.Sprintf("node %s runs another data format level: it did not take part", nodename))
				continue
			}
		}
		if !ok {
			continue
		}
		if t.orchestrationPending.GlobalExpect == instance.MonitorGlobalExpectAborted {
			// An abort runs no action: a failure an instance holds is
			// the one of the orchestration it aborted, or of one
			// that ended before it, not its own.
			continue
		}
		if instMon.State.IsOneOf(instance.MonitorStatesFailure...) {
			failure := fmt.Sprintf("%s on %s", instMon.State, nodename)
			if instMon.StateReason != "" {
				failure += ": " + instMon.StateReason
			} else if instMon.State.IsOneOf(instance.MonitorStateUnprovisionFailure, instance.MonitorStatePurgeFailed) {
				// The reason a child holding the instance for good
				// failed it, read again from what the cluster holds, as
				// the failure of a peer carries no reason.
				if reason := protectedChild(instMon.Children); reason != "" {
					failure += ": " + reason
				}
			}
			failures = append(failures, failure)
		}
	}
	if len(failures) == 0 {
		return
	}
	t.orchestrationPending.Failed = true
	t.orchestrationPending.Error = strings.Join(failures, ", ")
}

// clearStateSpokenToPeers puts the instance back to idle when the state it
// ends on was there to be read by the peers rather than by an operator.
//
// A resize walks a chain in stages, and a node that has finished says so in
// its state, because a peer only grows a replicated link once every node has
// grown what is under it. Every node is done by the time this runs, so there
// is nobody left to tell, and an instance holding the size it was asked for
// is not something to keep reporting: the size is in the status. So is a node
// that checked what a provision would take, and saw a peer's check fail. A
// failure stays, as the state of every failed action does.
func (t *Manager) clearStateSpokenToPeers() {
	switch t.state.State {
	case instance.MonitorStateResizeSuccess, instance.MonitorStatePreflightSuccess:
		t.state.State = instance.MonitorStateIdle
	}
}

// doneAndIdle marks the orchestration as done on the local instance and
// sets the state to idle.
func (t *Manager) doneAndIdle() {
	t.done()
	if t.state.State != instance.MonitorStateIdle {
		t.change = true
		t.state.State = instance.MonitorStateIdle
	}
}

// done() sets marks the orchestration as done on the local instance.
// It can be used instead of doneAndIdle() when we want a state to linger
// after the orchestration is ended.
// OrchestrationIsDone is set to true when orchestrationID is set.
func (t *Manager) done() {
	if t.state.OrchestrationID != uuid.Nil && !t.state.OrchestrationIsDone {
		t.log.Tracef("set OrchestrationIsDone -> true for OrchestrationID %s", t.state.OrchestrationID)
		t.change = true
		t.state.OrchestrationIsDone = true
	} else if !t.state.OrchestrationIsDone {
		t.log.Tracef("skip change OrchestrationIsDone (OrchestrationID is nil)")
	}
}

func (t *Manager) orchestrationIsDoneOnAll() bool {
	switch t.state.GlobalExpect {
	case instance.MonitorGlobalExpectPurged, instance.MonitorGlobalExpectDeleted:
		// A peer whose instance monitor starts has not taken the
		// orchestration on yet.
		if len(t.peersStarting()) > 0 {
			return false
		}
	}
	for nodename, oImon := range t.AllInstanceMonitors() {
		if t.ignoredPeers[nodename] {
			// Its monitor is the last applied, frozen: it would never
			// be seen done.
			continue
		}
		// The id of a peer shutting down is the one of its daemon
		// shutdown, no orchestration it will ever say done: waited
		// for, it held the orchestration until its data was dropped.
		if !oImon.OrchestrationIsDone && globalExpectID(oImon) != uuid.Nil {
			msg := fmt.Sprintf("state:%s orchestrationID:%s", oImon.State, oImon.OrchestrationID)
			if t.waitConvergedOrchestrationMsg[nodename] != msg {
				t.log.Infof("orchestration progress on node %s: %s", nodename, msg)
				t.waitConvergedOrchestrationMsg[nodename] = msg
			}
			return false
		} else {
			// OrchestrationIsDone or no OrchestrationID
			msg := fmt.Sprintf("state:%s orchestrationID:%s", oImon.State, oImon.OrchestrationID)
			if t.waitConvergedOrchestrationMsg[nodename] != msg {
				t.log.Infof("orchestration done on node %s: %s", nodename, msg)
				t.waitConvergedOrchestrationMsg[nodename] = msg
			}
		}
	}
	if len(t.waitConvergedOrchestrationMsg) > 0 {
		t.log.Infof("orchestration is done on all nodes")
		t.waitConvergedOrchestrationMsg = make(map[string]string)
	}
	return true
}

func (t *Manager) orchestrationIsDoneOnPeers() bool {
	for nodename, oImon := range t.AllInstanceMonitors() {
		if nodename == t.localhost {
			continue
		}
		// The id of a peer shutting down is the one of its daemon
		// shutdown, no orchestration it will ever say done: waited
		// for, it held the orchestration until its data was dropped.
		if !oImon.OrchestrationIsDone && globalExpectID(oImon) != uuid.Nil {
			msg := fmt.Sprintf("state:%s orchestrationID:%s", oImon.State, oImon.OrchestrationID)
			if t.waitConvergedOrchestrationMsg[nodename] != msg {
				t.log.Infof("orchestration progress on node %s: %s", nodename, msg)
				t.waitConvergedOrchestrationMsg[nodename] = msg
			}
			return false
		} else {
			// OrchestrationIsDone or no OrchestrationID
			msg := fmt.Sprintf("state:%s orchestrationID:%s", oImon.State, oImon.OrchestrationID)
			if t.waitConvergedOrchestrationMsg[nodename] != msg {
				t.log.Infof("orchestration done on node %s: %s", nodename, msg)
				t.waitConvergedOrchestrationMsg[nodename] = msg
			}
		}
	}
	if len(t.waitConvergedOrchestrationMsg) > 0 {
		t.log.Infof("orchestration is done on all nodes")
		t.waitConvergedOrchestrationMsg = make(map[string]string)
	}
	return true
}

// clearStoppedFlagOnRequest lowers the stopped flag when a user asked for the
// object to be up.
//
// The flag is lowered on every instance in the scope, including the ones that
// stay down, because the request is about the object: an instance left
// flagged would not be a candidate the next time the object has to move.
func (t *Manager) clearStoppedFlagOnRequest() {
	switch t.state.GlobalExpect {
	case instance.MonitorGlobalExpectStarted,
		instance.MonitorGlobalExpectRestarted,
		instance.MonitorGlobalExpectPlaced,
		instance.MonitorGlobalExpectPlacedAt:
	default:
		return
	}
	if !t.isStopped() {
		return
	}
	t.log.Infof("clear the stopped flag: the object is wanted up")
	if err := t.unsetStopped(); err != nil {
		t.log.Errorf("clear the stopped flag: %s", err)
	}
}

// isLocalStatusCurrent says the status of the local instance was computed
// from the configuration the daemon has of the instance, as their checksums
// say. A status computed from a former configuration, as right after a peer
// sent a new one, says what that one had: n/a for an instance with no
// resource yet, not provisioned for one with others. A decision on it waits
// for the status the configuration change refreshes. A status saying no
// checksum, as one from an agent that does not, is taken as current.
//
// The status it waits for is asked for, not waited for until the next
// scheduled one: the status the configuration change refreshed may have been
// lost, and a purge waited 9 minutes for the next (qatests 525.08).
func (t *Manager) isLocalStatusCurrent() bool {
	csum := t.instStatus[t.localhost].ConfigCsum
	if csum == "" || t.instConfig.Checksum == "" || csum == t.instConfig.Checksum {
		t.waitLocalStatusMsg = ""
		return true
	}
	msg := fmt.Sprintf("wait for a status of the local instance computed from the configuration %s, the status says %s", t.instConfig.Checksum, csum)
	if msg != t.waitLocalStatusMsg {
		t.log.Infof("%s", msg)
		t.waitLocalStatusMsg = msg
	}
	t.scheduleEventRefresh("a status of the current configuration is waited for")
	return false
}

// childInstanceProvisioned says why the child instance of a relation on a
// node still holds its parent unprovisioned: it is provisioned, and nothing
// otherwise. A child instance whose own teardown failed does not hold it: the
// parent goes on, and the verdict of the orchestration says what failed.
// A relation to a whole object is not looked at, its instances may live on
// other nodes.
// childInstanceBeingDeleted returns why the purge of a parent waits for the
// instance of a child node relation still being purged or deleted, "" when
// it does not: a volume purged as the service using it was unprovisioned,
// and before its instance was deleted, was gone with the configuration of
// the service naming it still there, kept for good by a delete failing
// (qatests 512.07.3). A child whose purge or delete failed holds nothing.
func childInstanceBeingDeleted(relation string) string {
	p, node, err := naming.Relation(relation).Split()
	if err != nil || node == "" {
		return ""
	}
	// Its status unset is the instance gone: the deletion of the status,
	// announced as its monitor is unset, is what wakes the parent.
	if instance.StatusData.GetByPathAndNode(p, node) == nil {
		return ""
	}
	mon := instance.MonitorData.GetByPathAndNode(p, node)
	if mon == nil {
		return ""
	}
	switch mon.GlobalExpect {
	case instance.MonitorGlobalExpectPurged, instance.MonitorGlobalExpectDeleted:
	default:
		return ""
	}
	if mon.State.IsOneOf(instance.MonitorStatesFailure...) {
		return ""
	}
	return fmt.Sprintf("is being deleted (%s)", mon.State)
}

// keepsUnconfiguredRelation returns why a relation the configuration no
// longer lists is kept, or empty: a child instance still purged or deleted.
// A service purged unprovisions its volume resources first, which unclaim the
// volume, removing the service from its children before the service instance
// is gone: a purge of the volume then waits for it all the same, as
// setWaitChildren does for a child configured. It goes with a later
// configuration update, once the instance is gone.
// heldChildren returns the children of the object waited for, with their avail
// status: all of them, but the ones a vol lists and which released it.
func (t *Manager) heldChildren() map[string]status.T {
	if t.path.Kind != naming.KindVol {
		return t.state.Children
	}
	children := make(map[string]status.T, len(t.state.Children))
	for relation, availStatus := range t.state.Children {
		if releasedChild(t.path, relation) {
			t.log.Tracef("child %s uses the volume no more: not waited for", relation)
			continue
		}
		children[relation] = availStatus
	}
	return children
}

// releasedChild says whether the child of a relation released the vol: the
// children of a vol are the objects whose volume resource claimed it, and the
// claim stays in the vol configuration when the volume resource leaves the
// configuration of its object rather than being unprovisioned, so the vol
// would wait for ever for an object using it no more, its stop and its purge
// held. The configuration of the child, on the node of the relation, or on
// every node for a relation to the whole object, using the vol no more says it
// released it. A child whose configuration is unknown holds it, as before: for
// a relation to the whole object, a node of its scope whose configuration is
// unknown, as a node not heard from, may still use it.
func releasedChild(vol naming.Path, relation string) bool {
	p, node, err := naming.Relation(relation).Split()
	if err != nil {
		return false
	}
	uses := func(cfg *instance.Config) bool {
		return cfg.ActorConfig == nil || slices.Contains(cfg.ActorConfig.Uses, vol.String())
	}
	if node != "" {
		cfg := instance.ConfigData.GetByPathAndNode(p, node)
		return cfg != nil && !uses(cfg)
	}
	configs := instance.ConfigData.GetByPath(p)
	if len(configs) == 0 {
		return false
	}
	for _, cfg := range configs {
		if uses(cfg) {
			return false
		}
		for _, scopeNode := range cfg.Scope {
			if _, ok := configs[scopeNode]; !ok {
				return false
			}
		}
	}
	return true
}

func keepsUnconfiguredRelation(name, relation string) string {
	if name != "Child" {
		return ""
	}
	if reason := childInstanceBeingDeleted(relation); reason != "" {
		return "the instance " + reason
	}
	return ""
}

func childInstanceProvisioned(relation string) string {
	p, node, err := naming.Relation(relation).Split()
	if err != nil || node == "" {
		return ""
	}
	st := instance.StatusData.GetByPathAndNode(p, node)
	if st == nil || !st.Provisioned.IsOneOf(provisioned.True, provisioned.Mixed) {
		return ""
	}
	if mon := instance.MonitorData.GetByPathAndNode(p, node); mon != nil {
		tornDown := slices.Contains([]instance.MonitorGlobalExpect{instance.MonitorGlobalExpectPurged, instance.MonitorGlobalExpectUnprovisioned, instance.MonitorGlobalExpectDeleted}, mon.GlobalExpect)
		if tornDown && mon.State.IsOneOf(instance.MonitorStatesFailure...) {
			return ""
		}
	}
	return fmt.Sprintf("is provisioned (%s)", st.Provisioned)
}

// skipsNodeAway says whether the leader of an unprovision or a purge goes on
// without the instance of a peer away: only if the request was forced. A
// node away with an instance up or provisioned as the request came was
// refused it without --force; one that left since, as one restarting its
// daemon or entering a maintenance, is waited for, until it is back and runs
// its part or the maintenance grace period drops its data: the leader does
// not release shared resources under it unless the operator forced it.
func (t *Manager) skipsNodeAway(nodename string) bool {
	return t.isNodeAway(nodename) && forceAway(t.state.GlobalExpectOptions)
}

// isNodeAway says the peer is away, its daemon stopped, starting, rejoining,
// shutting down or upgrading: its instance, its data kept in the cluster, runs no
// orchestration, and the leader of an unprovision or a purge waited for its
// retained status until the maintenance grace period dropped it.
func (t *Manager) isNodeAway(nodename string) bool {
	if nodename == t.localhost {
		return false
	}
	mon, ok := t.nodeMonitor[nodename]
	return ok && mon.State.IsAwayFromObjects()
}

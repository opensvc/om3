package imon

import (
	"bytes"
	"crypto/md5"
	"errors"
	"fmt"
	"net"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/opensvc/om3/v3/core/network"

	"github.com/google/uuid"

	"github.com/opensvc/om3/v3/core/freeze"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/nodeselector"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/placement"
	"github.com/opensvc/om3/v3/core/priority"
	"github.com/opensvc/om3/v3/core/provisioned"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/core/topology"
	"github.com/opensvc/om3/v3/daemon/expectstamp"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/daemon/runner"
	"github.com/opensvc/om3/v3/util/errcontext"
	"github.com/opensvc/om3/v3/util/pubsub"
	"github.com/opensvc/om3/v3/util/stringslice"
	"github.com/opensvc/om3/v3/util/xsession"
)

// statusRunner is a goroutine that ensures status updates are processed sequentially based on priority.
// It listens to needStatusQ channel to manage and process status update requests.
// It handles cancellation via the context and logs warnings for any errors during status evaluation.
func (t *Manager) statusRunner() {
	started := make(chan bool)
	go func(started chan<- bool) {
		started <- true
		var prio priority.T
		for {
			select {
			case <-t.ctx.Done():
				return
			case prio = <-t.needStatusQ:
				t.statusQueued.Store(true)
				if err := t.runStatus(prio); err != nil {
					t.log.Warnf("status evaluation command: %s", err)
				}
				t.statusQueued.Store(false)
				select {
				case <-t.ctx.Done():
					return
				case t.cmdC <- cmdStatusDone{}:
				}
			}
		}
	}(started)
	<-started
}

// onStatusDone orchestrates again once a status evaluation is over.
//
// An orchestration waits while one runs, for the status it posts: the
// InstanceStatusUpdated it publishes is what orchestrates again. That event
// can be handled before the evaluation is marked over, the command posting
// the status before it exits, and the orchestration it fires then waits on an
// evaluation that is about to end, for an event already handled. A status
// that did not change publishes no event at all. Either way nothing else
// orchestrates again, and an orchestration halfway through, as one whose
// action is done and whose state is to settle, stays there.
func (t *Manager) onStatusDone() {
	t.updateOrchestrateUpdate()
}

func (t *Manager) onChange() {
	t.enableDelayTimer()
	t.updateIsLeader()
	t.delayOrchestrateEnabled = true
	t.delayUpdateEnabled = true
}

func (t *Manager) updateOrchestrateUpdate() {
	t.enableDelayTimer()
	t.delayPreUpdateEnabled = true
	t.delayOrchestrateEnabled = true
	t.delayUpdateEnabled = true
}

// enableDelayTimer reset delayTimer with delayDuration is the timer is not yet
// enabled.
func (t *Manager) enableDelayTimer() {
	if t.delayTimerEnabled {
		return
	}
	t.delayTimer.Reset(t.delayDuration)
	t.delayTimerEnabled = true
}

// onDelayTimer is run when the delay timer is fired.
// It runs the enabled delayed actions:
//
//	updateIfChange() if delayPreUpdateEnabled
//	orchestrate() if delayOrchestrateEnabled
//	updateIfChange() if delayUpdateEnabled
//
// It also clears the delayTimerEnabled
func (t *Manager) onDelayTimer() {
	t.delayTimerEnabled = false
	if t.delayPreUpdateEnabled {
		t.delayPreUpdateEnabled = false
		t.updateIfChange()
	}
	if t.delayOrchestrateEnabled {
		t.delayOrchestrateEnabled = false
		t.orchestrate()
	}
	if t.delayUpdateEnabled {
		t.delayUpdateEnabled = false
		t.updateIfChange()
	}
	t.onOrchestrationClearCheck()
}

func (t *Manager) initRelationAvailStatus() {
	config := instance.ConfigData.GetByPathAndNode(t.path, t.localhost)
	if config == nil {
		t.log.Infof("skip relations avail status cache init: no config cached yet")
		return
	}
	// The filters of all the relations are added in one operation of the
	// bus, before their statuses are read, for no update to fall between.
	var filters pubsub.Filters
	var inits []func()
	do := func(relation naming.Relation, name string, cache map[string]status.T) {
		relationS := relation.String()
		if objectPath, node, err := relation.Split(); err != nil {
			t.log.Warnf("init relation %s status cache: split %s: %s", name, relation, err)
		} else if node == "" {
			t.log.Infof("init relation subscribe to %s %s object avail status updates and deletes", name, objectPath)
			filters.Add(&msgbus.ObjectStatusUpdated{}, pubsub.Label{"path", objectPath.String()})
			filters.Add(&msgbus.ObjectStatusDeleted{}, pubsub.Label{"path", objectPath.String()})
			inits = append(inits, func() {
				if st := object.StatusData.GetByPath(objectPath); st != nil {
					t.log.Infof("init relation %s %s avail status init to %s", name, relation, st.Avail)
					cache[relationS] = st.Avail
				} else {
					t.log.Infof("init relation %s %s avail status init to %s", name, relation, status.Undef)
					cache[relationS] = status.Undef
				}
			})
		} else {
			t.log.Infof("subscribe to %s %s@%s instance avail status updates and deletes", name, objectPath, node)
			filters.Add(&msgbus.InstanceStatusUpdated{}, pubsub.Label{"path", objectPath.String()}, pubsub.Label{"node", node})
			filters.Add(&msgbus.InstanceStatusDeleted{}, pubsub.Label{"path", objectPath.String()}, pubsub.Label{"node", node})
			inits = append(inits, func() {
				if st := instance.StatusData.GetByPathAndNode(objectPath, node); st != nil {
					t.log.Infof("init relation %s %s avail status init to %s", name, relation, st.Avail)
					cache[relationS] = st.Avail
				} else {
					t.log.Infof("init relation %s %s avail status init to %s", name, relation, status.Undef)
					cache[relationS] = status.Undef
				}
			})
		}
	}
	if config.ActorConfig != nil {
		for _, relation := range config.ActorConfig.Children {
			do(relation, "Child", t.state.Children)
		}
		for _, relation := range config.ActorConfig.Parents {
			do(relation, "Parent", t.state.Parents)
		}
	}
	t.sub.AddFilters(filters)
	for _, f := range inits {
		f()
	}
}

func (t *Manager) onRelationObjectStatusDeleted(c *msgbus.ObjectStatusDeleted) {
	if c.Path == t.path {
		// Can't relate to self.
		return
	}
	changes := false
	do := func(relation string, name string, cache map[string]status.T) {
		if v, ok := cache[relation]; ok && v != status.Undef {
			t.log.Infof("update relation %s %s avail status change %s -> %s (deleted object)", name, relation, cache[relation], status.Undef)
			cache[relation] = status.Undef
			changes = true
		}
	}
	do(c.Path.String(), "Child", t.state.Children)
	do(c.Path.String(), "Parent", t.state.Parents)
	if changes {
		t.change = true
		t.onChange()
	}
}

func (t *Manager) onRelationInstanceStatusDeleted(c *msgbus.InstanceStatusDeleted) {
	if c.Path == t.path {
		// Can't relate to self.
		return
	}
	t.onAffinityInstanceStatus(c.Path, c.Node, status.Undef)
	t.onVolumeInstanceStatusDeleted(c)
	changes := false
	do := func(relation string, name string, cache map[string]status.T) {
		if _, ok := cache[relation]; ok {
			t.log.Infof("update relation %s %s avail status change %s -> %s (deleted instance)", name, relation, cache[relation], status.Undef)
			cache[relation] = status.Undef
			changes = true
		}
	}
	do(c.Path.String()+"@"+c.Node, "Child", t.state.Children)
	do(c.Path.String()+"@"+c.Node, "Parent", t.state.Parents)

	if changes {
		t.change = true
		t.onChange()
	}
}

func (t *Manager) onRelationObjectStatusUpdated(c *msgbus.ObjectStatusUpdated) {
	if c.Path == t.path {
		// Can't relate to self. This case is handled by onInstanceStatusUpdated.
		return
	}
	relation := c.Path.String()
	changes := false
	do := func(relation string, name string, cache map[string]status.T) {
		if cache[relation] != c.Value.Avail {
			t.log.Infof("update relation %s %s avail status change %s -> %s", name, relation, cache[relation], c.Value.Avail)
			cache[relation] = c.Value.Avail
			changes = true
		} else {
			t.log.Tracef("update relation %s %s avail status unchanged", name, relation)
		}
	}
	if _, ok := t.state.Children[relation]; ok {
		do(relation, "Child", t.state.Children)
	}
	if _, ok := t.state.Parents[relation]; ok {
		do(relation, "Parent", t.state.Parents)
	}
	if changes {
		t.change = true
		t.onChange()
	} else if t.isShutdownWaitingLocalChild(c) {
		t.onChange()
	}
}

func (t *Manager) onRelationInstanceStatusUpdated(c *msgbus.InstanceStatusUpdated) {
	if c.Path == t.path {
		// Can't relate to self. This case is handled by onInstanceStatusUpdated.
		return
	}
	t.onAffinityInstanceStatus(c.Path, c.Node, c.Value.Avail)
	t.onVolumeInstanceStatusUpdated(c)
	changes := false
	relation := c.Path.String() + "@" + c.Node
	do := func(relation string, name string, cache map[string]status.T) {
		if cache[relation] != c.Value.Avail {
			t.log.Infof("update relation %s %s avail status change %s -> %s", name, relation, cache[relation], c.Value.Avail)
		} else {
			t.log.Tracef("update relation %s %s avail status unchanged", name, relation)
		}
		cache[relation] = c.Value.Avail
		changes = true
	}
	if _, ok := t.state.Children[relation]; ok {
		do(relation, "Child", t.state.Children)
	}
	if _, ok := t.state.Parents[relation]; ok {
		do(relation, "Parent", t.state.Parents)
	}
	if changes {
		t.change = true
		t.onChange()
	}
}

func (t *Manager) onMyInstanceStatusUpdated(srcNode string, srcCmd *msgbus.InstanceStatusUpdated) {
	// The node publishes its status again: its last one, kept while it
	// was away, is stale.
	delete(t.awayStatus, srcCmd.Node)
	if srcCmd.Node == t.localhost {
		// Armed from the status kept, which may be newer than the one
		// of the event: the first refresh stores its status before its
		// event is read.
		defer func() { t.armOutdatedTimer(t.instStatus[t.localhost].OutdatedAt) }()
	}
	instStatus, ok := t.instStatus[srcCmd.Node]
	switch {
	case !ok:
		t.log.Tracef("ObjectStatusUpdated %s from InstanceStatusUpdated on %s create instance status", srcNode, srcCmd.Node)
	case instStatus.UpdatedAt.Before(srcCmd.Value.UpdatedAt):
		t.log.Tracef("ObjectStatusUpdated %s from InstanceStatusUpdated on %s update instance status with avail %s", srcNode, srcCmd.Node, srcCmd.Value.Avail)
	default:
		t.log.Tracef("ObjectStatusUpdated %s from InstanceStatusUpdated on %s skip update instance from obsolete status avail %s", srcNode, srcCmd.Node, srcCmd.Value.Avail)
		return
	}
	t.instStatus[srcCmd.Node] = srcCmd.Value
	if ok && srcCmd.Node != t.localhost {
		t.refreshOnPeerChange(srcCmd.Node, instStatus, srcCmd.Value)
	}
	if srcCmd.Node != t.localhost {
		t.onPeerWrites(srcCmd.Node, srcCmd.Value)
		t.recordFilesSource(srcCmd.Node)
	}
	if srcCmd.Node == t.localhost {
		t.janitorVolumes()
		// The stopped flag of an instance a tombstone blocks waits for
		// a known status.
		t.applyTombstoneIssue()
	}
	t.mergePeerFrozen()
	t.mergePeerStopped()
	t.clearStonith(srcCmd.Node, srcCmd.Value.Avail)
	t.handleResourceFiles(srcCmd)
}

func (t *Manager) onInstanceConfigUpdated(srcNode string, srcCmd *msgbus.InstanceConfigUpdated) {
	if srcCmd.Node == t.localhost {
		t.onLocalInstanceConfigUpdated(srcCmd)
	}

	// updates scope nodes, the latest object status depends on srcCmd instance config.
	t.scopeNodes = append([]string{}, srcCmd.Value.Scope...)
	t.log.Tracef("updated from %s ObjectStatusUpdated InstanceConfigUpdated on %s scopeNodes=%s", srcNode, srcCmd.Node, t.scopeNodes)
}

func (t *Manager) onLocalInstanceConfigUpdated(srcCmd *msgbus.InstanceConfigUpdated) {
	if srcCmd.Value.UpdatedAt.Before(t.instConfig.UpdatedAt) || (srcCmd.Value.UpdatedAt.Equal(t.instConfig.UpdatedAt) && instance.ConfigEqual(&t.instConfig, &srcCmd.Value)) {
		// drop already loaded localhost instance config (during worker init loads local instance config cache)
		// we don't want to run an extra instance status evaluation.
		// omon use both local instance config cache or event to start imon.
		//
		// A config of the same date is dropped when it says the same only:
		// the date is the one of the config file, and the node changes
		// what the file evaluates to without touching it, as the images
		// its resources prefetch with the engine or the prefetch default
		// of the node. Dropped, the outcome of a prefetch would be matched
		// with the images of the config before, and the status not
		// refreshed.
		t.log.Tracef("ignore already loaded local instance config update")
		return
	}

	janitorInstStatus := func(scope []string) {
		cfgNodes := make(map[string]any)

		// init a instance.Status for new peers not yet in the instStatus map
		for _, node := range srcCmd.Value.Scope {
			cfgNodes[node] = nil
			if _, ok := t.instStatus[node]; !ok {
				t.instStatus[node] = instance.Status{Avail: status.Undef}
			}
		}

		// delete the instStatus key for peers gone out of scope
		for node := range t.instStatus {
			if _, ok := cfgNodes[node]; !ok {
				t.log.Tracef("drop instance status cache for node %s (node no longer in the object's expanded node list)", node)
				delete(t.instStatus, node)
				// A node out of scope writes nothing of the object.
				if err := object.ForgetWrites(t.path.VarDir(), node); err != nil {
					t.log.Warnf("forget the writes of %s: %s", node, err)
				}
			}
		}

		// A peer entering the scope may have published its status before:
		// its writes are recorded from the status cached.
		for _, node := range scope {
			if slices.Contains(t.scopeNodes, node) {
				// In the scope before: its statuses were recorded
				// as they came.
				continue
			}
			if instStatus, ok := t.instStatus[node]; ok && node != t.localhost && !instStatus.UpdatedAt.IsZero() {
				t.recordPeerWrites(node, instStatus)
			}
		}
	}

	janitorRelations := func(relations []naming.Relation, name string, currentRelations map[string]status.T) {
		// m is a map representation of relations, used to determine
		// if a relation in cache is still in the configured relations
		m := make(map[string]any)

		for _, relation := range relations {
			relationS := relation.String()
			m[relationS] = nil
			if _, ok := currentRelations[relationS]; ok {
				continue
			} else if objectPath, node, err := relation.Split(); err != nil {
				t.log.Warnf("janitor relations %s status cache: split %s: %s", name, relation, err)
				continue
			} else {
				t.log.Infof("janitor relations subscribe to %s %s avail status updates and deletes", name, relationS)
				if node == "" {
					t.sub.AddFilter(&msgbus.ObjectStatusUpdated{}, pubsub.Label{"path", objectPath.String()})
					t.sub.AddFilter(&msgbus.ObjectStatusDeleted{}, pubsub.Label{"path", objectPath.String()})
					if st := object.StatusData.GetByPath(objectPath); st != nil {
						t.log.Infof("janitor relations %s %s avail status init to %s", name, relation, st.Avail)
						currentRelations[relationS] = st.Avail
					} else {
						t.log.Infof("janitor relations %s %s avail status init to %s", name, relation, status.Undef)
						currentRelations[relationS] = status.Undef
					}
					t.change = true
				} else {
					t.sub.AddFilter(&msgbus.InstanceStatusUpdated{}, pubsub.Label{"path", objectPath.String()}, pubsub.Label{"node", node})
					t.sub.AddFilter(&msgbus.InstanceStatusDeleted{}, pubsub.Label{"path", objectPath.String()}, pubsub.Label{"node", node})
					if st := instance.StatusData.GetByPathAndNode(objectPath, node); st != nil {
						t.log.Infof("janitor relations %s %s avail status init to %s", name, relation, st.Avail)
						currentRelations[relationS] = st.Avail
					} else {
						t.log.Infof("janitor relations %s %s avail status init to %s", name, relation, status.Undef)
						currentRelations[relationS] = status.Undef
					}
					t.change = true
				}
			}
		}
		droppedRelations := make([]string, 0)
		for relationS := range currentRelations {
			if _, ok := m[relationS]; !ok {
				if reason := keepsUnconfiguredRelation(name, relationS); reason != "" {
					t.log.Infof("janitor relations keep %s %s: %s", name, relationS, reason)
					continue
				}
				droppedRelations = append(droppedRelations, relationS)
				t.log.Infof("janitor relations unsubscribe from %s %s avail status updates and deletes", name, relationS)
				// The filters removed are the ones the relation was
				// subscribed with.
				objectPath, node, _ := naming.Relation(relationS).Split()
				if node == "" {
					t.sub.DelFilter(&msgbus.ObjectStatusUpdated{}, pubsub.Label{"path", objectPath.String()})
					t.sub.DelFilter(&msgbus.ObjectStatusDeleted{}, pubsub.Label{"path", objectPath.String()})
				} else {
					t.sub.DelFilter(&msgbus.InstanceStatusUpdated{}, pubsub.Label{"path", objectPath.String()}, pubsub.Label{"node", node})
					t.sub.DelFilter(&msgbus.InstanceStatusDeleted{}, pubsub.Label{"path", objectPath.String()}, pubsub.Label{"node", node})
				}
			}
		}
		for _, relationS := range droppedRelations {
			delete(currentRelations, relationS)
			t.log.Tracef("drop %s relation %s status", name, relationS)
		}
	}

	t.releaseRemovedAddresses(t.instConfig, srcCmd.Value)
	t.instConfig = srcCmd.Value
	// Another version of the config: the records killing it change, as
	// with a version kept by an edit or a touch.
	t.refreshTombstones()
	t.log.Tracef("refresh resource monitor states on local instance config updated")
	t.initResourceMonitor()
	janitorInstStatus(srcCmd.Value.Scope)
	if srcCmd.Value.ActorConfig != nil {
		janitorRelations(srcCmd.Value.ActorConfig.Children, "Child", t.state.Children)
		janitorRelations(srcCmd.Value.ActorConfig.Parents, "Parent", t.state.Parents)
	}
	t.janitorAffinities()
	// config has changed refresh resource monitor states
	t.requestStatusRefresh(t.instConfig.Priority)
}

func (t *Manager) onMyInstanceStatusDeleted(c *msgbus.InstanceStatusDeleted) {
	if st, ok := t.instStatus[c.Node]; ok {
		t.noteAwayStatus(c.Node, st)
		t.setStonith(c.Node, c.PeerDropAt)
		t.log.Tracef("drop deleted instance status from node %s", c.Node)
		delete(t.instStatus, c.Node)
	}
}

// onPeerLostWrites records that the instance of a peer the cluster lost no
// longer writes the data of the object, since it was lost, and refreshes the
// status of the local instance, whose copies of the data stop aging then.
func (t *Manager) onPeerLostWrites(peer string, at time.Time) {
	changed, err := object.PeerWritesStopped(t.path.VarDir(), peer, at)
	if err != nil {
		t.log.Warnf("record the writes of the lost node %s stopped: %s", peer, err)
		return
	}
	if changed {
		t.log.Infof("the writes of the lost node %s stopped at %s", peer, at.Format(time.RFC3339))
		t.scheduleEventRefresh("the writes of the lost node " + peer + " stopped")
	}
}

// onPeerWrites records whether the instance of a peer writes the data of the
// object, as the status it publishes says, when its record here says
// otherwise, and refreshes the status of the local instance, whose copies of
// the data age or stop aging with it.
func (t *Manager) onPeerWrites(peer string, value instance.Status) {
	if value.UpdatedAt.IsZero() {
		// A placeholder for a peer whose status is not known says
		// nothing of its writes.
		return
	}
	if !slices.Contains(t.scopeNodes, peer) {
		// A status of a node out of scope, cached still, is no
		// instance of the object.
		return
	}
	t.recordPeerWrites(peer, value)
}

// recordPeerWrites records whether the instance of a peer in the scope of the
// object writes its data, as its status says, when its record says otherwise.
func (t *Manager) recordPeerWrites(peer string, value instance.Status) {
	changed, err := object.PeerWrites(t.path.VarDir(), peer, value)
	if err != nil {
		t.log.Warnf("record the writes of %s: %s", peer, err)
		return
	}
	if changed {
		t.log.Infof("the writes of %s are %s, as its status says", peer, map[bool]string{true: "running", false: "stopped"}[object.IsWriting(value)])
		t.scheduleEventRefresh("the writes of " + peer + " changed")
	}
}

func (t *Manager) onInstanceStatusDeleted(c *msgbus.InstanceStatusDeleted) {
	if t.path != c.Path {
		t.onRelationInstanceStatusDeleted(c)
	} else if c.Node != t.localhost && !c.PeerDropAt.IsZero() {
		// The object monitor forwards it only when the object status
		// changes, which a peer lost may not change: its configuration,
		// dropped first, already took its instance out.
		t.onPeerLostWrites(c.Node, c.PeerDropAt)
	}
}

func (t *Manager) onObjectStatusUpdated(c *msgbus.ObjectStatusUpdated) {
	if t.path == c.Path {
		t.onMyObjectStatusUpdated(c)
	} else {
		t.onRelationObjectStatusUpdated(c)
	}
}

func (t *Manager) onObjectStatusDeleted(c *msgbus.ObjectStatusDeleted) {
	if t.path != c.Path {
		t.onRelationObjectStatusDeleted(c)
	}
}

func (t *Manager) onMyObjectStatusUpdated(c *msgbus.ObjectStatusUpdated) {
	if c.SrcEv != nil {
		switch srcCmd := c.SrcEv.(type) {
		case *msgbus.InstanceStatusDeleted:
			t.onMyInstanceStatusDeleted(srcCmd)
		case *msgbus.InstanceStatusUpdated:
			t.onMyInstanceStatusUpdated(c.Node, srcCmd)
		case *msgbus.InstanceConfigUpdated:
			t.onInstanceConfigUpdated(c.Node, srcCmd)
		case *msgbus.InstanceConfigDeleted:
			// Do nothing here: omon is canceling our context
		case *msgbus.InstanceMonitorDeleted:
			if srcCmd.Node == t.localhost {
				// this is not expected
				t.log.Warnf("unexpected received ObjectStatusUpdated from self InstanceMonitorDeleted")
			} else {
				t.onInstanceMonitorDeletedFromNode(srcCmd.Node)
			}
		case *msgbus.InstanceMonitorUpdated:
			t.onInstanceMonitorUpdated(srcCmd)
		}
	}
	t.objStatus = c.Value
	t.onChange()
}

// onProgressInstanceMonitor updates the fields of instance.Monitor applying policies:
// if state goes from stopping/shutting to idle and local expect is started, reset the
// local expect, so the resource restart is disabled.
func (t *Manager) onProgressInstanceMonitor(c *msgbus.ProgressInstanceMonitor) {
	if c.IsOrphaned {
		t.onOrphanedProgress(c)
		return
	}
	if t.state.State == c.State {
		// Another command runs the action a command already reported,
		// or the same one reports it again: its process is watched
		// too, and the end of the first one must not end its action.
		// The action the monitor runs was reported by no command, and
		// the end of one reporting the same does not end it.
		if len(t.reporters) > 0 {
			t.reporters[c.SessionID]++
		}
		return
	}

	// state change
	if !t.state.SessionID.IsZero() && t.state.SessionID != c.SessionID {
		t.log.Warnf("received progress instance monitor for wrong session_id state %s(%s) -> %s(%s)", t.state.State, &t.state.SessionID, c.State, &c.SessionID)
	}
	t.log.Infof("progress instance monitor state %s -> %s", t.state.State, c.State)
	t.change = true
	t.state.State = c.State
	if c.State == instance.MonitorStateIdle {
		t.state.SessionID.Zero()
	} else {
		t.state.SessionID = c.SessionID
	}
	if c.State.IsDoing() {
		t.reporters = map[xsession.ID]int{c.SessionID: 1}
	} else {
		t.reporters = nil
	}

	// local expect change ?
	switch c.State {
	case instance.MonitorStateStopProgress, instance.MonitorStateUnprovisionProgress, instance.MonitorStateShutdownProgress:

		switch t.state.LocalExpect {
		case instance.MonitorLocalExpectStarted:
			if !c.IsPartial {
				t.disableMonitor("user is stopping the instance")
			}
		}
	}

	t.onChange()
	t.updateIfChange()
}

// onOrphanedProgress ends the action of a command whose process ended
// without reporting the end of its action, as a command killed.
//
// The state of the action was kept for good: the daemon shutdown waited for
// its end until its timeout, and the orchestrations for an instance idle,
// until the instance was cleared by hand. The instance goes back to idle,
// as a clear does and as the instance monitor starts, not to the failure
// of the action, which nothing reported: the orchestrations decide from the
// status, refreshed here as the action did not evaluate the one it left.
//
// The process of every command ends, most after they reported the end of
// their action: the instance left the state of the action then, cleared
// maybe, and may be in the one of another command or of an action the
// monitor runs, which the end of this process says nothing of. Nor does it
// say the end of the same action another command still runs: the action
// ends with the last of the processes that reported it.
func (t *Manager) onOrphanedProgress(c *msgbus.ProgressInstanceMonitor) {
	if !t.state.State.IsDoing() || t.reporters[c.SessionID] == 0 {
		return
	}
	if t.reporters[c.SessionID]--; t.reporters[c.SessionID] == 0 {
		delete(t.reporters, c.SessionID)
	}
	if len(t.reporters) > 0 {
		t.log.Infof("a command that reported %s ended without reporting the end of its action (session_id %s): another command still runs it", t.state.State, &c.SessionID)
		return
	}
	t.log.Warnf("the command that reported %s ended without reporting the end of its action (session_id %s): set instance monitor state %s -> %s", t.state.State, &c.SessionID, t.state.State, c.State)
	t.change = true
	t.state.State = c.State
	t.state.SessionID.Zero()
	t.reporters = nil
	t.requestStatusRefresh(t.instConfig.Priority)
	t.onChange()
	t.updateIfChange()
}

// clearShutdownOrchestrationID drops the id of the daemon shutdown of the
// node when the local expect leaves shutdown, as the revert of a shutdown that
// failed. The id named no orchestration: nothing would end it, so it stayed,
// the monitoring of the instance up was never enabled again, and the peers
// read it as an orchestration running here. The id of a global expect is
// kept: the shutdown did not set it.
func (t *Manager) clearShutdownOrchestrationID() {
	if t.state.GlobalExpect != instance.MonitorGlobalExpectNone || t.state.OrchestrationID == uuid.Nil {
		return
	}
	t.state.OrchestrationID = uuid.Nil
	t.state.OrchestrationIsDone = false
	t.logSetOrchestrationID(uuid.Nil)
}

func (t *Manager) onSetInstanceMonitor(c *msgbus.SetInstanceMonitor) {
	if t.holdRequest(c) {
		return
	}
	if c.Value.GlobalExpect != nil && *c.Value.GlobalExpect == instance.MonitorGlobalExpectAborted {
		t.refuseHeldRequest("aborted")
	}
	doState := func() error {
		if c.Value.State == nil {
			return nil
		}
		if _, ok := instance.MonitorStateToString[*c.Value.State]; !ok {
			err := fmt.Errorf("%w %s", instance.ErrInvalidState, *c.Value.State)
			t.log.Warnf("set instance monitor: %s", err)
			return err
		}
		if *c.Value.State == instance.MonitorStateInit {
			err := fmt.Errorf("%w %s", instance.ErrInvalidState, *c.Value.State)
			return err
		}
		if t.state.State != *c.Value.State {
			t.log.Infof("set instance monitor state %s -> %s", t.state.State, *c.Value.State)
			t.change = true
			t.state.State = *c.Value.State
			t.reporters = nil
		}
		return nil
	}

	globalExpectRefused := func() {
		t.publisher.Pub(&msgbus.SetInstanceMonitorRefused{
			Path:  t.path,
			Node:  t.localhost,
			Value: c.Value,
		}, t.pubLabels...)
	}

	doGlobalExpect := func() error {
		if c.Value.GlobalExpect == nil {
			return nil
		}
		if _, ok := instance.MonitorGlobalExpectStrings[*c.Value.GlobalExpect]; !ok {
			err := fmt.Errorf("%w %s", instance.ErrInvalidGlobalExpect, *c.Value.GlobalExpect)
			t.log.Warnf("set instance monitor: %s", err)
			globalExpectRefused()
			return err
		}
		if t.state.OrchestrationID != uuid.Nil && *c.Value.GlobalExpect != instance.MonitorGlobalExpectAborted {
			err := fmt.Errorf("orchestration %s (>%s) already in progress", t.state.OrchestrationID, t.state.GlobalExpect)
			return err
		}
		// Clone global expect options to prevent data race when we have to update its
		// value when we guess destinations
		var globalExpectOptions any = c.Value.GlobalExpectOptions

		// A tombstone kills the config here, and no delete of it is to
		// come: nothing starts or provisions the instance until the
		// operator purges it or keeps it here.
		if issue, _ := t.tombstoneIssue(); issue != "" && refusedByTombstone(*c.Value.GlobalExpect) {
			err := fmt.Errorf("%s", issue)
			t.log.Infof("set instance monitor: %s", err)
			globalExpectRefused()
			return err
		}

		// The orchestration of the object would read the instance data of
		// a node of another data format level, frozen, and would not
		// reach that node: only the abort of the one in progress is
		// accepted.
		if reason := t.dataCompatPause(); reason != "" && *c.Value.GlobalExpect != instance.MonitorGlobalExpectAborted {
			err := fmt.Errorf("%s: use the --local actions", reason)
			t.log.Infof("set instance monitor: %s", err)
			globalExpectRefused()
			return err
		}

		switch *c.Value.GlobalExpect {
		case instance.MonitorGlobalExpectPlacedAt:
			options, ok := c.Value.GlobalExpectOptions.(instance.MonitorGlobalExpectOptionsPlacedAt)
			if !ok || len(options.Destination) == 0 {
				// Switch cmd without explicit target nodes.
				// Select some nodes automatically.
				dst := t.nextPlacedAtCandidate()
				if dst == "" {
					err := fmt.Errorf("no destination node candidate: a switch moves the object to an instance not up and provisioned, its hard affinities let start")
					t.log.Infof("set instance monitor: %s", err)
					globalExpectRefused()
					return err
				}
				options.Destination = []string{dst}
				globalExpectOptions = options
			} else if options.Live && len(options.Destination) > 1 {
				err := fmt.Errorf("live migration is not possible with multiple destinations")
				globalExpectRefused()
				return err
			} else {
				want := options.Destination
				can, err := t.nextPlacedAtCandidates(want)
				if err != nil {
					err2 := fmt.Errorf("no destination node could be selected from %s: %s", want, err)
					t.log.Infof("set instance monitor: %s", err)
					globalExpectRefused()
					return err2
				}
				if can == "" {
					err := fmt.Errorf("no destination node could be selected from %s: a switch moves the object to a provisioned instance its hard affinities let start", want)
					t.log.Infof("set instance monitor: %s", err)
					globalExpectRefused()
					return err
				} else if can != want[0] {
					t.log.Infof("set instance monitor: change destination nodes from %s to %s", want, can)
				}
				options.Destination = []string{can}
				globalExpectOptions = options
			}
			// A destination whose start something no resync lifts would
			// refuse is refused now, nothing stopped: the source waits for
			// the others before it stops (see setWaitDestination).
			if o, ok := globalExpectOptions.(instance.MonitorGlobalExpectOptionsPlacedAt); ok {
				if l := t.unliftableBlockers(o.Destination); len(l) > 0 {
					err := fmt.Errorf("the destination can not start: %s", strings.Join(l, "; "))
					t.log.Infof("set instance monitor: %s", err)
					globalExpectRefused()
					return err
				}
			}
		case instance.MonitorGlobalExpectUnprovisioned, instance.MonitorGlobalExpectPurged, instance.MonitorGlobalExpectProvisioned:
			reason := t.provisionDisabledRefusal(*c.Value.GlobalExpect)
			if reason == "" && *c.Value.GlobalExpect == instance.MonitorGlobalExpectProvisioned && t.objStatus.Topology != topology.Flex {
				// The hard affinities never let the object start
				// anywhere: a provision starting it would wait for
				// nothing.
				reason = t.hardAffinityNeverMet(t.scopeNodes)
			}
			if reason == "" && *c.Value.GlobalExpect == instance.MonitorGlobalExpectPurged {
				reason = t.usedByProtectedRefusal(c.Value.GlobalExpectOptions)
			}
			if reason == "" && *c.Value.GlobalExpect != instance.MonitorGlobalExpectProvisioned && !forceAway(c.Value.GlobalExpectOptions) {
				reason = t.awayInstancesRefusal(*c.Value.GlobalExpect)
			}
			if reason != "" {
				err := fmt.Errorf("%s", reason)
				t.log.Infof("set instance monitor: %s", err)
				globalExpectRefused()
				return err
			}
		case instance.MonitorGlobalExpectDeleted:
			reason := t.usedByProtectedRefusal(c.Value.GlobalExpectOptions)
			if reason == "" && !forceAway(c.Value.GlobalExpectOptions) {
				reason = t.awayInstancesRefusal(*c.Value.GlobalExpect)
			}
			if reason != "" {
				err := fmt.Errorf("%s", reason)
				t.log.Infof("set instance monitor: %s", err)
				globalExpectRefused()
				return err
			}
		case instance.MonitorGlobalExpectStarted:
			if v, reason := t.isRequestedStartable(); !v {
				err := fmt.Errorf("%s", reason)
				t.log.Infof("set instance monitor: refuse to start %s: %s", t.path, err)
				globalExpectRefused()
				return err
			}
		case instance.MonitorGlobalExpectPlaced:
			// A giveback moves the object to the instance the ha rules
			// start: one the hard affinities let start is to exist, or
			// it stops the object everywhere.
			if reason, _ := t.hardAffinityRefusal(t.provisionedInstances(nil)); reason != "" {
				err := fmt.Errorf("no node to give the object back to: %s", reason)
				t.log.Infof("set instance monitor: %s", err)
				globalExpectRefused()
				return err
			}
		}
		for node, instMon := range t.instMonitor {
			if instMon.GlobalExpect == *c.Value.GlobalExpect {
				continue
			}
			if instMon.GlobalExpect == instance.MonitorGlobalExpectInit {
				continue
			}
			if instMon.GlobalExpect == instance.MonitorGlobalExpectNone {
				continue
			}
			if instMon.GlobalExpectUpdatedAt.After(t.state.GlobalExpectUpdatedAt) {
				err := fmt.Errorf("more recent global expect %s on node %s", instMon.GlobalExpect, node)
				t.log.Infof("set instance monitor: %s", t.path, err)
				globalExpectRefused()
				return err
			}
		}

		if *c.Value.GlobalExpect != t.state.GlobalExpect {
			if *c.Value.GlobalExpect == instance.MonitorGlobalExpectAborted {
				t.savePendingOrchestration()
			}
			t.change = true
			t.state.GlobalExpect = *c.Value.GlobalExpect
			t.state.GlobalExpectOptions = globalExpectOptions
			// update GlobalExpectUpdated now
			// This will allow remote nodes to pickup most recent value:
			// stamped after every stamp seen, whatever the skew of the
			// clock of this node with the ones of the peers.
			t.state.GlobalExpectUpdatedAt = expectstamp.Next(time.Now(), t.seenGlobalExpectStamps()...)
			t.globalExpectSeenAt = time.Now()

			// reset state to idle to allow the new orchestration to begin
			if !t.abortLeavesState(*c.Value.GlobalExpect) {
				t.state.State = instance.MonitorStateIdle
			}
			t.state.OrchestrationIsDone = false
		}
		return nil
	}

	doLocalExpect := func() error {
		if c.Value.LocalExpect == nil {
			return nil
		}
		switch *c.Value.LocalExpect {
		case instance.MonitorLocalExpectNone:
		case instance.MonitorLocalExpectEvicted:
		case instance.MonitorLocalExpectStarted:
		case instance.MonitorLocalExpectShutdown:
		default:
			err := fmt.Errorf("%w %s", instance.ErrInvalidLocalExpect, *c.Value.LocalExpect)
			t.log.Warnf("set instance monitor: %s", err)
			return err
		}
		target := *c.Value.LocalExpect
		if target == instance.MonitorLocalExpectShutdown {
			// The shutdown asked last is the one whose revert is
			// taken. The local expect to give back is the one left
			// for the first: a shutdown asked over another leaves
			// nothing but shutdown.
			if t.state.LocalExpect != target {
				t.localExpectBeforeShutdown = t.state.LocalExpect
			}
			t.shutdownID = c.Value.CandidateOrchestrationID
			t.takeShutdown()
		}
		if t.state.LocalExpect != target {
			leavesShutdown := t.state.LocalExpect == instance.MonitorLocalExpectShutdown
			t.setLocalExpect(target, "set instance monitor: update local expect to %s", target)
			t.change = true
			if leavesShutdown {
				t.clearShutdownOrchestrationID()
			}
		}
		return nil
	}

	// doRevertShutdown undoes the local expect shutdown of a daemon shutdown
	// that failed. The revert is decided here, where the local expect is
	// owned: the requester reads a monitor published with a delay, and its
	// request may be read after the ask it follows was dropped, another
	// shutdown was asked, or the monitor was started again. A monitor not
	// in shutdown, or in the one of another daemon shutdown, is left as
	// it is.
	doRevertShutdown := func() error {
		id := c.Value.RevertShutdownID
		if id == uuid.Nil {
			return nil
		}
		if t.state.LocalExpect != instance.MonitorLocalExpectShutdown || t.shutdownID != id {
			t.log.Infof("set instance monitor: no local expect shutdown of the daemon shutdown %s to revert", id)
			return nil
		}
		// An instance the shutdown did take down is given none, not the
		// started it left: started would have the resource restart start
		// it again once the node is idle, where the operator is left to
		// say what a daemon going on after a failed shutdown runs.
		before := t.localExpectBeforeShutdown
		if before == instance.MonitorLocalExpectStarted && !t.isLocalStarted() {
			before = instance.MonitorLocalExpectNone
		}
		t.setLocalExpect(before, "set instance monitor: revert local expect %s to %s", instance.MonitorLocalExpectShutdown, before)
		t.change = true
		t.shutdownID = uuid.Nil
		t.clearShutdownOrchestrationID()
		return nil
	}

	err := errors.Join(doState(), doGlobalExpect(), doLocalExpect(), doRevertShutdown())

	if v, ok := c.Err.(errcontext.ErrCloseSender); ok {
		v.Send(err)
		v.Close()
	}

	refuse := func(reason string) {
		t.publisher.Pub(&msgbus.ObjectOrchestrationRefused{
			Node:         t.localhost,
			Path:         t.path,
			ID:           c.Value.CandidateOrchestrationID.String(),
			Reason:       reason,
			GlobalExpect: c.Value.GlobalExpect,
		}, t.pubLabels...)
	}

	switch {
	case err != nil:
		// The request was refused, so the id its requester was handed does
		// not become the id of this monitor's orchestration.
		//
		// It used to, whenever anything had changed the monitor in the same
		// pass, which is not the same thing as the request having been taken
		// on. The monitor was then left naming an orchestration that never
		// ran, with no global expect to reach and so nothing to end it, and
		// every later request was refused as "already in progress" until an
		// abort cleared it. A start asked right after a create, while the
		// peer monitors were not known yet, did exactly this.
		refuse(err.Error())
	case !t.change:
		refuse(fmt.Sprintf("set instance monitor request => no changes: %v", c.Value))
	case c.Value.CandidateOrchestrationID != uuid.Nil && t.state.OrchestrationID != c.Value.CandidateOrchestrationID:
		t.logSetOrchestrationID(c.Value.CandidateOrchestrationID)
		t.state.OrchestrationID = c.Value.CandidateOrchestrationID
		if t.endWithDeletion {
			// The instance monitor lives on: the end held back for its
			// deletion is announced now, as it is not an abort.
			t.endWithDeletion = false
			t.publishOrchestrationEnded()
		}
		// The orchestration before it ended, its peers clearing it or
		// not: its end is announced before this one is accepted.
		t.publishOrchestrationEnding()
		t.savePendingOrchestration()
		if t.state.LocalExpect == instance.MonitorLocalExpectShutdown && t.shutdownID == c.Value.CandidateOrchestrationID {
			// The orchestration accepted here is dropped for the
			// shutdown of the node, as one displaced: its requester
			// is told now it is aborted, not left to wait for a
			// daemon stopping.
			t.publishOrchestrationAborted()
		}
		t.publishOrchestrationAccepted()
		t.setNextPendingOrchestration()
	}
	if t.change {
		t.onChange()
	}
}

func (t *Manager) onNodeConfigUpdated(c *msgbus.NodeConfigUpdated) {
	t.readyDuration = c.Value.ReadyPeriod
	t.orchestrate()
	t.updateIfChange()
}

func (t *Manager) onNodeMonitorUpdated(c *msgbus.NodeMonitorUpdated) {
	t.nodeMonitor[c.Node] = c.Value
	if !c.Value.State.IsAwayFromObjects() {
		// Back, the node publishes its instance status, if it has
		// one: what it was away with is history.
		delete(t.awayStatus, c.Node)
	}
	t.onChange()
}

func (t *Manager) onForgetPeer(c *msgbus.ForgetPeer) {
	delete(t.nodeMonitor, c.Node)
	delete(t.nodeStats, c.Node)
	delete(t.nodeStatus, c.Node)
	delete(t.ignoredPeers, c.Node)
	delete(t.seenDone, c.Node)
	t.onChange()
}

func (t *Manager) onHeartbeatPeerCompatUpdated(c *msgbus.HeartbeatPeerCompatUpdated) {
	if c.Value.IsIgnored == t.ignoredPeers[c.Node] {
		return
	}
	if c.Value.IsIgnored {
		if t.ignoredPeers == nil {
			t.ignoredPeers = make(map[string]bool)
		}
		t.ignoredPeers[c.Node] = true
	} else {
		delete(t.ignoredPeers, c.Node)
	}
	t.onChange()
}

func (t *Manager) onNodeStatusUpdated(c *msgbus.NodeStatusUpdated) {
	t.nodeStatus[c.Node] = c.Value
	t.onChange()
}

func (t *Manager) onNodeStatsUpdated(c *msgbus.NodeStatsUpdated) {
	t.nodeStats[c.Node] = c.Value
	if t.objStatus.ActorStatus != nil && t.objStatus.ActorStatus.PlacementPolicy == placement.Score {
		t.onChange()
	}
}

func (t *Manager) onInstanceMonitorUpdated(c *msgbus.InstanceMonitorUpdated) {
	// ignore self msgbus.InstanceMonitorUpdated
	if c.Node != t.localhost {
		t.onRemoteInstanceMonitorUpdated(c)
	}
}

func (t *Manager) onRemoteInstanceMonitorUpdated(c *msgbus.InstanceMonitorUpdated) {
	remote := c.Node
	instMon := c.Value
	t.log.Tracef("updated instance imon from peer node %s -> global expect:%s, state: %s", remote, instMon.GlobalExpect, instMon.State)
	t.instMonitor[remote] = instMon
	t.noteCarrying(remote, instMon)
	t.noteDone(remote, instMon)
	t.recordFilesSource(remote)
	t.convergeGlobalExpectFromRemote()
	t.updateOrchestrateUpdate()
	t.replayDeferredEventRefresh()
}

func (t *Manager) onInstanceMonitorDeletedFromNode(node string) {
	if node == t.localhost {
		// this is not expected
		t.log.Warnf("onInstanceMonitorDeletedFromNode should never be called from localhost")
		return
	}
	t.log.Tracef("delete remote instance imon from node %s", node)
	delete(t.instMonitor, node)
	t.convergeGlobalExpectFromRemote()
	t.updateOrchestrateUpdate()
	t.replayDeferredEventRefresh()
}

func (t *Manager) GetInstanceMonitor(node string) (instance.Monitor, bool) {
	if t.localhost == node {
		return t.state, true
	}
	m, ok := t.instMonitor[node]
	return m, ok
}

func (t *Manager) AllInstanceMonitorState(s instance.MonitorState) bool {
	for _, instMon := range t.AllInstanceMonitors() {
		if instMon.State != s {
			return false
		}
	}
	return true
}

func (t *Manager) AllInstanceMonitors() map[string]instance.Monitor {
	m := make(map[string]instance.Monitor)
	m[t.localhost] = t.state
	for node, instMon := range t.instMonitor {
		if node == t.localhost {
			err := fmt.Errorf("Func AllInstanceMonitors is not expected to have localhost in o.instMonitor keys")
			t.log.Errorf("%s", err)
			panic(err)
		}
		m[node] = instMon
	}
	return m
}

func (t *Manager) isHAOrchestrateable() (bool, string) {
	if issue, _ := t.tombstoneIssue(); issue != "" {
		return false, issue
	}
	if reason := t.dataCompatPause(); reason != "" {
		return false, reason
	}
	if (t.objStatus.Topology == topology.Failover) && (t.objStatus.Avail == status.Warn) {
		return false, "failover object is warn state"
	}
	switch t.objStatus.Provisioned {
	case provisioned.Mixed:
		return false, "mixed object provisioned state"
	case provisioned.False:
		return false, "false object provisioned state"
	}
	// This prevents from taking HA decision too early: during daemon startup
	// it can take time to be aware of all peers instance monitor and statuses.
	if ok, reason := t.hasInstanceMonitorAndStatusOnPeers(); !ok {
		return false, reason
	}
	return true, ""
}

// hasInstanceMonitorAndStatusOnPeers checks if all (alive) peer nodes in scope have
// published both monitor state and instance status.
// Returns true and an empty string if conditions are met,
// otherwise false and a reason message.
func (t *Manager) hasInstanceMonitorAndStatusOnPeers() (bool, string) {
	for _, peer := range t.instConfig.Scope {
		if peer == t.localhost {
			continue
		}
		if _, ok := t.nodeStatus[peer]; !ok {
			// there is no peer node state, no need to wait for peer instance
			// monitor state or status
			continue
		}
		if peerImon, ok := t.instMonitor[peer]; !ok || peerImon.State == instance.MonitorStateInit {
			return false, fmt.Sprintf("wait for instance monitor state on peer %s", peer)
		}
		if peerIStatus, ok := t.instStatus[peer]; !ok || peerIStatus.UpdatedAt.IsZero() {
			return false, fmt.Sprintf("wait for instance status on peer %s", peer)
		}
	}
	return true, ""
}

// isRequestedStartable says whether a start someone asks for is accepted.
//
// The daemon starts an object on its own only when every instance is
// provisioned, a mixed object being one whose state is to be looked at
// first. A start asked for has a way to work as soon as one instance is
// provisioned, as the start candidates are the provisioned instances only:
// it is refused when none is, which would leave the orchestration with no
// instance to start, and never ending.
func (t *Manager) isRequestedStartable() (bool, string) {
	if issue, _ := t.tombstoneIssue(); issue != "" {
		return false, issue
	}
	if ok, reason := t.isWarnFailoverStartable(); !ok {
		return false, reason
	}
	switch t.objStatus.Provisioned {
	case provisioned.False:
		return false, "false object provisioned state"
	case provisioned.Mixed:
		if len(t.provisionedInstances(nil)) == 0 {
			return false, "mixed object provisioned state, and no instance provisioned to start"
		}
	}
	if ok, reason := t.hasInstanceMonitorAndStatusOnPeers(); !ok {
		return false, reason
	}
	if t.isStarted() {
		return false, "already started"
	}
	nodes := t.provisionedInstances(nil)
	if reason := t.hardAffinityNeverMet(nodes); reason != "" {
		return false, reason
	}
	reason, follows := t.hardAffinityRefusal(nodes)
	if reason != "" {
		// No node satisfies the hard affinities yet: the start waits
		// for an object they name to come up, as one the same request
		// starts, and fails if none shows it does.
		t.log.Infof("the start waits for the hard affinities: %s", reason)
	}
	if len(follows) > 0 {
		t.log.Infof("the start waits for %s, starting first in its hard affinity cycle", follows)
	}
	return true, "object is startable"
}

// provisionedInstances returns the nodes of the scope whose instance is
// provisioned, or has nothing to provision, and that accept says yes to when
// it is not nil.
func (t *Manager) provisionedInstances(accept func(instance.Status) bool) []string {
	var l []string
	for _, node := range t.scopeNodes {
		instStatus, ok := t.instStatus[node]
		if !ok || !instStatus.Provisioned.IsOneOf(provisioned.True, provisioned.NotApplicable) {
			continue
		}
		if accept != nil && !accept(instStatus) {
			continue
		}
		l = append(l, node)
	}
	return l
}

func (t *Manager) isStartable() (bool, string) {
	if v, reason := t.isHAOrchestrateable(); !v {
		return false, reason
	}
	if t.isStarted() {
		return false, "already started"
	}
	return true, "object is startable"
}

// isStarted says the object runs all it should. A flex object whose status
// holds no flex data runs all it should with one instance up, as a failover
// object: with no target, none up is not started.
func (t *Manager) isStarted() bool {
	target, ok := t.flexTarget()
	if !ok {
		target = 1
	}
	return isObjectStarted(t.objStatus.Topology, t.objStatus.Avail, t.objStatus.UpInstancesCount, target)
}

// isObjectStarted says an object runs all it should: up for a failover
// object, and as many up instances as its target for a flex one, which is up
// from its first instance on.
func isObjectStarted(topo topology.T, avail status.T, upInstancesCount, flexTarget int) bool {
	switch topo {
	case topology.Flex:
		return upInstancesCount >= flexTarget
	case topology.Failover:
		return avail == status.Up
	default:
		return false
	}
}

func (t *Manager) needOrchestrate(c cmdOrchestrate) {
	if c.state == instance.MonitorStateInit {
		return
	}
	select {
	case <-t.ctx.Done():
		return
	default:
	}
	t.endAction(c)
	select {
	case <-t.ctx.Done():
		return
	default:
	}
	t.orchestrate()
}

// endAction sets the state an action ended on, when the instance is still in
// the state of the action: an instance evicted by the monitor action switch
// takes the reason of its eviction.
func (t *Manager) endAction(c cmdOrchestrate) {
	if t.state.State != c.state {
		return
	}
	t.change = true
	t.state.State = c.newState
	if c.newState == instance.MonitorStateEvicted {
		t.state.StateReason = t.evictReason
	}
	t.updateIfChange()
}

func (t *Manager) sortCandidates(candidates []string) []string {
	switch t.objStatus.PlacementPolicy {
	case placement.NodesOrder:
		return t.sortWithNodesOrderPolicy(candidates)
	case placement.Spread:
		return t.sortWithSpreadPolicy(candidates)
	case placement.Score:
		return t.sortWithScorePolicy(candidates)
	case placement.Shift:
		return t.sortWithShiftPolicy(candidates)
	case placement.LastStart:
		return t.sortWithLastStartPolicy(candidates)
	default:
		return []string{}
	}
}

// sortWithSpreadPolicy sorts candidates by the md5 of the object path and the
// nodename, as v2 did: each object has an order of its own, so the objects of
// a cluster spread over its nodes, and the order is stable while the nodes
// are.
func (t *Manager) sortWithSpreadPolicy(candidates []string) []string {
	return spreadOrder(t.path, candidates)
}

func spreadOrder(p naming.Path, candidates []string) []string {
	l := append([]string{}, candidates...)
	sums := make(map[string][md5.Size]byte, len(l))
	for _, nodename := range l {
		sums[nodename] = md5.Sum([]byte(p.String() + nodename))
	}
	sort.SliceStable(l, func(i, j int) bool {
		a, b := sums[l[i]], sums[l[j]]
		return bytes.Compare(a[:], b[:]) < 0
	})
	return l
}

// sortWithScorePolicy sorts candidates by descending cluster.NodeStats.Score
func (t *Manager) sortWithScorePolicy(candidates []string) []string {
	l := append([]string{}, candidates...)
	sort.SliceStable(l, func(i, j int) bool {
		var si, sj int
		if stats, ok := t.nodeStats[l[i]]; ok {
			si = stats.Score
		}
		if stats, ok := t.nodeStats[l[j]]; ok {
			sj = stats.Score
		}
		return si > sj
	})
	return l
}

func (t *Manager) sortWithLoadAvgPolicy(candidates []string) []string {
	l := append([]string{}, candidates...)
	sort.SliceStable(l, func(i, j int) bool {
		var si, sj float64
		if stats, ok := t.nodeStats[l[i]]; ok {
			si = stats.Load15M
		}
		if stats, ok := t.nodeStats[l[j]]; ok {
			sj = stats.Load15M
		}
		return si > sj
	})
	return l
}

func (t *Manager) sortWithLastStartPolicy(candidates []string) []string {
	l := append([]string{}, candidates...)
	sort.SliceStable(l, func(i, j int) bool {
		var si, sj time.Time
		if instStatus, ok := t.instStatus[l[i]]; ok {
			si = instStatus.LastStartedAt
		}
		if instStatus, ok := t.instStatus[l[j]]; ok {
			sj = instStatus.LastStartedAt
		}
		return si.After(sj)
	})
	return l
}

// sortWithShiftPolicy rotates the nodes order by the index of the scaler
// slice, as v2 did, so the slices of a scaler lead on successive nodes. An
// object that is no slice is not rotated.
func (t *Manager) sortWithShiftPolicy(candidates []string) []string {
	return shiftOrder(t.sortWithNodesOrderPolicy(candidates), t.path.ScalerSliceIndex())
}

func shiftOrder(ordered []string, index int) []string {
	n := len(ordered)
	if n == 0 || index <= 0 {
		return ordered
	}
	i := index % n
	return append(append([]string{}, ordered[i:]...), ordered[:i]...)
}

func (t *Manager) sortWithNodesOrderPolicy(candidates []string) []string {
	var l []string
	for _, node := range t.scopeNodes {
		if slices.Contains(candidates, node) {
			l = append(l, node)
		}
	}
	return l
}

func (t *Manager) nextPlacedAtCandidates(want []string) (string, error) {
	expr := strings.Join(want, " ")
	var wantNodes []string
	nodes, err := nodeselector.Expand(expr)
	if err != nil {
		return "", err
	}
	provisionedNodes := t.provisionedInstances(nil)
	for _, node := range nodes {
		if _, ok := t.instStatus[node]; !ok {
			continue
		}
		if !slices.Contains(provisionedNodes, node) {
			// A switch starts the destination, which an unprovisioned
			// instance cannot be.
			continue
		}
		if !t.isHardAffinitySatisfied(node) {
			continue
		}
		wantNodes = append(wantNodes, node)
	}
	return strings.Join(wantNodes, ","), nil
}

func (t *Manager) nextPlacedAtCandidate() string {
	if t.objStatus.Topology == topology.Flex {
		return ""
	}
	var candidates []string
	candidates = append(candidates, t.scopeNodes...)
	candidates = t.sortBySoftAffinity(t.sortCandidates(candidates))

	// A switch starts the destination: an instance not up, and provisioned,
	// on a node the hard affinities let it start on.
	provisionedNodes := t.provisionedInstances(func(instStatus instance.Status) bool {
		return instStatus.Avail.Is(status.Down, status.StandbyDown, status.StandbyUp)
	})
	for _, candidate := range candidates {
		if slices.Contains(provisionedNodes, candidate) && t.isHardAffinitySatisfied(candidate) {
			return candidate
		}
	}
	return ""
}

func (t *Manager) IsInstanceStatusNotApplicable(node string) (bool, bool) {
	instStatus, ok := t.instStatus[node]
	if !ok {
		return false, false
	}
	switch instStatus.Avail {
	case status.NotApplicable:
		return true, true
	default:
		return false, true
	}
}

// IsInstanceNotStarted says the instance of node did not start there, its
// start failed or the monitor action switch evicted it, which leaves the node
// out of the placement, and whether its monitor is known.
func (t *Manager) IsInstanceNotStarted(node string) (bool, bool) {
	instMon, ok := t.GetInstanceMonitor(node)
	if !ok {
		return false, false
	}
	return instMon.State.IsOneOf(instance.MonitorStatesNotStarted...), true
}

func (t *Manager) IsNodeMonitorStatusRankable(node string) (bool, bool) {
	nodeMonitor, ok := t.nodeMonitor[node]
	if !ok {
		return false, false
	}
	return nodeMonitor.State.IsRankable(), true
}

// isPeerNodeThawing says a peer node still frozen is being thawed: its node
// monitor carries the unfrozen global expect, and its thaw did not fail. It
// is a candidate already. A cluster thaw thaws each node when they all carry
// it, and a node thawed before it sees a peer thawed would otherwise take the
// leadership of the instances that peer leads, and ready them, for the
// moment it takes: the peer, seeing a peer ready, clears its own ready state
// and waits its ready period again, which delays its restarts behind the
// ones of lower priority it did not have to clear. The local node is a
// candidate once thawed only: it takes no initiative while frozen.
func (t *Manager) isPeerNodeThawing(nodename string) bool {
	if nodename == t.localhost {
		return false
	}
	nodeMonitor, ok := t.nodeMonitor[nodename]
	if !ok {
		return false
	}
	return nodeMonitor.GlobalExpect == node.MonitorGlobalExpectUnfrozen && nodeMonitor.State != node.MonitorStateUnfreezeFailure
}

func (t *Manager) newIsHALeader() bool {
	return t.isStartCandidateLeader(true)
}

// isStartCandidateLeader says the local instance is the one to start, among
// the instances that could start at all.
//
// isDaemonDecision leaves out the instances the daemon may not start on its
// own: the frozen ones, where an operator said the daemon may not act, and
// the ones a stop flagged stopped on purpose, or one of whose resources a
// stop of its own flagged: a start of the instance would start the resource
// back, which the flag is there to prevent. Those are the rules about
// whether the daemon is allowed to act. Every other rule, being not
// applicable, unprovisioned, unrankable or start failed, says the instance
// cannot start whoever is asking, and holds for a start a user requested just
// as much, as do the hard affinities, which the start command enforces too.
// The soft affinities rank the candidates ahead of the placement policy.
// isWarnFailoverStartable says whether a start asked of a failover object in
// warn is accepted. Instances up on two nodes are a split, which a start
// would not mend. A single instance up in part, as one a sync restore --stop
// left with its disks up and its apps down on purpose, is completed by a
// start, as v2 did: it is then the one instance to start, the others to
// start next to it holding the same disks, so it must be able to.
//
// A start the daemon decides on its own still refuses a failover object in
// warn.
func (t *Manager) isWarnFailoverStartable() (bool, string) {
	if t.objStatus.Topology != topology.Failover || t.objStatus.Avail != status.Warn {
		return true, ""
	}
	up := t.upOrWarnInstances()
	switch len(up) {
	case 0:
		return false, "failover object is warn state"
	case 1:
	default:
		return false, fmt.Sprintf("failover object is warn state, up on %s: stop all but one first", strings.Join(up, ", "))
	}
	if !slices.Contains(t.startCandidates(false), up[0]) {
		return false, fmt.Sprintf("failover object is warn state, partly up on %s, whose instance can not start", up[0])
	}
	return true, ""
}

// upOrWarnInstances returns the nodes of the scope whose instance is up or
// partly up.
func (t *Manager) upOrWarnInstances() []string {
	var l []string
	for _, node := range t.scopeNodes {
		if instStatus, ok := t.instStatus[node]; ok && instStatus.Avail.Is(status.Up, status.Warn) {
			l = append(l, node)
		}
	}
	return l
}

func (t *Manager) isStartCandidateLeader(isDaemonDecision bool) bool {
	candidates := t.startCandidates(isDaemonDecision)
	if !isDaemonDecision && t.objStatus.Topology == topology.Failover && t.state.GlobalExpect == instance.MonitorGlobalExpectStarted {
		// The instance a start asked of a failover object in warn
		// completes is the one to start: see isWarnFailoverStartable.
		// A giveback moves the object to its placement leader instead.
		if up := t.upOrWarnInstances(); len(up) == 1 && t.instStatus[up[0]].Avail == status.Warn {
			if slices.Contains(candidates, up[0]) {
				candidates = up
			} else {
				candidates = nil
			}
		}
	}

	var maxLeaders int = 1
	if target, ok := t.flexTarget(); ok {
		maxLeaders = target
	}

	i := stringslice.Index(t.localhost, candidates)
	if i < 0 {
		return false
	}
	return i < maxLeaders
}

// startCandidates returns the nodes an instance may start on, in the order
// of the placement policy and the soft affinities.
func (t *Manager) startCandidates(isDaemonDecision bool) []string {
	return t.startCandidatesWith(isDaemonDecision, true)
}

// startCandidatesWith returns the nodes an instance may start on, as
// startCandidates does, the hard affinities excluding nodes when
// hardAffinity is set.
func (t *Manager) startCandidatesWith(isDaemonDecision, hardAffinity bool) []string {
	var candidates []string

	for _, node := range t.scopeNodes {
		if v, ok := t.IsInstanceStatusNotApplicable(node); !ok || v {
			continue
		}
		if _, ok := t.nodeStatus[node]; !ok {
			continue
		}
		if _, ok := t.instStatus[node]; !ok {
			continue
		}
		if isDaemonDecision {
			if t.nodeStatus[node].IsFrozen() && !t.isPeerNodeThawing(node) || t.instStatus[node].IsFrozen() {
				continue
			}
			if t.instStatus[node].IsStopped() || len(t.instStatus[node].StoppedResources()) > 0 {
				continue
			}
		}
		if instStatus, ok := t.instStatus[node]; !ok || instStatus.Provisioned.IsOneOf(provisioned.Mixed, provisioned.False) {
			continue
		}
		if notStarted, ok := t.IsInstanceNotStarted(node); !ok || notStarted {
			continue
		}
		if v, ok := t.IsNodeMonitorStatusRankable(node); !ok || !v {
			continue
		}
		if hardAffinity && !t.isHardAffinitySatisfied(node) {
			continue
		}
		candidates = append(candidates, node)
	}
	return t.sortBySoftAffinity(t.sortCandidates(candidates))
}

// leaderCandidates returns the nodes an instance may lead on, in the order of
// the placement policy: not n/a, and not failed to start.
func (t *Manager) leaderCandidates() []string {
	var candidates []string
	for _, node := range t.scopeNodes {
		if v, ok := t.IsInstanceStatusNotApplicable(node); !ok || v {
			continue
		}
		if notStarted, ok := t.IsInstanceNotStarted(node); !ok || notStarted {
			continue
		}
		candidates = append(candidates, node)
	}
	return t.sortCandidates(candidates)
}

// provisionCandidates returns the nodes a provision may start the object on,
// in the order a start would: the leader candidates, provisioned or not,
// their hard affinities letting the object start there, those its soft
// affinities prefer first.
func (t *Manager) provisionCandidates() []string {
	var candidates []string
	for _, node := range t.leaderCandidates() {
		if t.isHardAffinitySatisfied(node) {
			candidates = append(candidates, node)
		}
	}
	return t.sortBySoftAffinity(candidates)
}

// flexTarget returns the number of up instances a flex object targets, and
// false for an object of another topology, or a flex one whose status holds
// no flex data: it is built from the instance configs, and a peer of another
// version may publish one without them, as during an upgrade of the cluster.
// A caller missing the target falls back to what it does for a failover
// object.
func (t *Manager) flexTarget() (int, bool) {
	if t.objStatus.Topology != topology.Flex || t.objStatus.Flex == nil {
		return 0, false
	}
	return t.objStatus.Flex.Target, true
}

func (t *Manager) newIsLeader() bool {
	candidates := t.leaderCandidates()

	var maxLeaders int = 1
	if target, ok := t.flexTarget(); ok {
		maxLeaders = target
	}

	i := stringslice.Index(t.localhost, candidates)
	if i < 0 {
		return false
	}
	return i < maxLeaders
}

func (t *Manager) updateIsLeader() {
	if t.objStatus.ActorStatus == nil {
		return
	}
	isLeader := t.newIsLeader()
	if isLeader != t.state.IsLeader {
		t.change = true
		t.state.IsLeader = isLeader
	}
	isHALeader := t.newIsHALeader()
	if isHALeader != t.state.IsHALeader {
		t.change = true
		t.state.IsHALeader = isHALeader
	}
	return
}

// doTransitionAction execute action and update transition states
func (t *Manager) doTransitionAction(action func() error, newState, successState, errorState instance.MonitorState) {
	t.transitionTo(newState)
	if action() != nil {
		t.transitionTo(errorState)
	} else {
		t.transitionTo(successState)
	}
}

func (t *Manager) queueLastAction(action func() error, newState, successState, errorState instance.MonitorState) {
	_ = runner.Run(t.instConfig.Priority, t.runnerLabel(newState.String()), func() error {
		t.doLastAction(action, newState, successState, errorState)
		return nil
	})
}

func (t *Manager) queueAction(action func() error, newState, successState, errorState instance.MonitorState) {
	if testQueueAction != nil {
		testQueueAction(newState, successState, errorState)
		return
	}
	_ = runner.Run(t.instConfig.Priority, t.runnerLabel(newState.String()), func() error {
		t.doAction(action, newState, successState, errorState)
		return nil
	})
}

// doAction runs action + background orchestration from action state result
//
// 1- set transient state to newState
// 2- run action
// 3- go orchestrateAfterAction(newState, successState or errorState)
func (t *Manager) doAction(action func() error, newState, successState, errorState instance.MonitorState) {
	t.transitionTo(newState)
	nextState := successState
	if action() != nil {
		nextState = errorState
	}
	go t.orchestrateAfterAction(newState, nextState)
}

func (t *Manager) doLastAction(action func() error, newState, successState, errorState instance.MonitorState) {
	t.transitionTo(newState)
	nextState := successState
	if action() != nil {
		nextState = errorState
	}
	t.done()
	go t.orchestrateAfterAction(newState, nextState)
}

func (t *Manager) initResourceMonitor() {
	if t.instConfig.ActorConfig == nil {
		return
	}
	// Stop any pending restart timers before init. We may be called after
	// instance config refreshed with some previous resource restart scheduled.
	t.cancelResourceOrchestrateSchedules()

	logDropped := func(or *orchestrationResource) {
		if or != nil && or.scheduled != nil {
			dropped := make([]string, 0)
			for rid := range or.scheduled {
				dropped = append(dropped, rid)
			}
			if len(dropped) > 0 {
				or.log.Infof("instance config has been updated: drop previously scheduled restarts %v", dropped)
			}
		}
	}
	logDropped(&t.regularResourceOrchestrate)
	logDropped(&t.standbyResourceOrchestrate)

	t.regularResourceOrchestrate.scheduled = make(map[string]bool)
	t.standbyResourceOrchestrate.scheduled = make(map[string]bool)

	if monitorAction, ok := t.getValidMonitorAction(0); !ok {
		t.initialMonitorAction = instance.MonitorActionNone
	} else {
		t.initialMonitorAction = monitorAction
	}

	hasMonitorActionNone := t.initialMonitorAction == instance.MonitorActionNone

	m := make(instance.ResourceMonitors, 0)
	for rid, rcfg := range t.instConfig.Resources {
		resourceMonitor := instance.ResourceMonitor{}
		if rcfg.Restart > 0 {
			resourceMonitor.Restart = &instance.ResourceMonitorRestart{
				Remaining: rcfg.Restart,
			}
			m[rid] = resourceMonitor
		}
		if rcfg.IsMonitored && hasMonitorActionNone {
			t.orchestrationResource(rcfg.IsStandby).log.Infof("rid %s is monitored, but monitor action is none", rid)
		}
	}
	t.state.Resources = m

	t.change = true
}

func (t *Manager) mergePeerFrozen() {
	if t.isPeerFrozenMerged {
		return
	}
	if t.instConfig.ActorConfig == nil {
		t.log.Tracef("object is not a actor, skip merge peer frozen")
		t.isPeerFrozenMerged = true
		return
	}
	if t.instConfig.ActorConfig.Orchestrate != "ha" {
		t.log.Tracef("object is not ha, skip merge peer frozen")
		t.isPeerFrozenMerged = true
		return
	}
	if len(t.scopeNodes) < 2 {
		t.log.Tracef("single node object does not need merge, skip merge peer frozen")
		t.isPeerFrozenMerged = true
		return
	}
	if t.state.GlobalExpect == instance.MonitorGlobalExpectUnfrozen {
		t.log.Tracef("global expect is unfrozen, skip merge peer frozen")
		t.isPeerFrozenMerged = true
		return
	}
	rejoinedAt := t.nodeStatus[t.localhost].RejoinedAt
	if rejoinedAt.IsZero() {
		// we will merge in the NodeRejoin event handler
		t.log.Tracef("not rejoined yet, defer merge peer frozen")
		return
	}
	instStatus, ok := t.instStatus[t.localhost]
	if !ok {
		t.log.Tracef("local instance status is not evaluated yet, defer merge peer frozen")
		return
	}
	if !instStatus.FrozenAt.IsZero() {
		t.log.Tracef("local instance is already frozen, skip merge peer frozen")
		t.isPeerFrozenMerged = true
		return
	}
	leftAt := t.nodeStatus[t.localhost].LeftAt
	if peer, frozenAt, ok := objectFreezeMissed(t.instStatus, t.localhost, leftAt, rejoinedAt); ok {
		msg := fmt.Sprintf("freeze %s instance because the object was frozen while this daemon was down (peer %s instance frozen at %s)", t.path, peer, frozenAt.Format(time.RFC3339))
		t.isPeerFrozenMerged = true
		if err := t.queueFreeze(); err != nil {
			t.log.Errorf("%s: %s", msg, err)
		} else {
			t.log.Infof(msg)
		}
		return
	}
	if len(t.instStatus) == len(t.scopeNodes) {
		t.log.Tracef("no peer instances frozen while this daemon was down")
		t.isPeerFrozenMerged = true
		return
	}
	if time.Now().After(rejoinedAt.Add(2 * time.Minute)) {
		t.log.Tracef("peer instances status still missing 2 minutes after rejoin, stop waiting to merge peer frozen state")
		t.isPeerFrozenMerged = true
		return
	}
}

// objectFreezeMissed finds a peer instance frozen by a freeze of the object
// while the local daemon was down, between leftAt and rejoinedAt, which the
// local instance must adopt.
//
// Only a freeze of the object is adopted: a peer instance frozen alone, or by
// an adoption of its own, stays the only one frozen.
func objectFreezeMissed(instStatus map[string]instance.Status, localhost string, leftAt, rejoinedAt time.Time) (peer string, frozenAt time.Time, ok bool) {
	for peer, peerStatus := range instStatus {
		if peer == localhost {
			continue
		}
		if peerStatus.FrozenScope != freeze.ScopeObject {
			continue
		}
		if peerStatus.FrozenAt.After(leftAt) && peerStatus.FrozenAt.Before(rejoinedAt) {
			return peer, peerStatus.FrozenAt, true
		}
	}
	return "", time.Time{}, false
}

// mergePeerStopped raises the stopped flag on the local instance when a peer
// instance was flagged while this daemon was down.
//
// A stop flags every instance of the object, and the instances of a node that
// is not there to hear it are left unflagged. Without this, a node coming
// back would be the one place the stop did not reach, and its daemon would
// start what the operator asked to be down: on a boot for an orchestrate=start
// object, on the next ha decision for an orchestrate=ha one. It is the same
// reason the frozen flag is merged, for the flag that took its place in the
// stop.
func (t *Manager) mergePeerStopped() {
	if t.isPeerStoppedMerged {
		return
	}
	done := func(format string, a ...any) {
		t.isPeerStoppedMerged = true
		t.log.Tracef("skip merge peer stopped: "+format, a...)
	}
	if t.instConfig.ActorConfig == nil {
		done("object is not an actor")
		return
	}
	switch t.instConfig.ActorConfig.Orchestrate {
	case "ha", "start":
	default:
		done("the daemon does not start this object on its own")
		return
	}
	if len(t.scopeNodes) < 2 {
		done("single node object does not need merge")
		return
	}
	switch t.state.GlobalExpect {
	case instance.MonitorGlobalExpectStarted,
		instance.MonitorGlobalExpectRestarted,
		instance.MonitorGlobalExpectPlaced,
		instance.MonitorGlobalExpectPlacedAt:
		// the object is wanted up: a stop older than this request is not a
		// reason to flag anything
		done("global expect is %s", t.state.GlobalExpect)
		return
	}
	if t.objectAvail().Is(status.Up) {
		// the object is up, so it is wanted up, whatever a stop older than
		// that asked of the peers
		done("the object is up")
		return
	}
	rejoinedAt := t.nodeStatus[t.localhost].RejoinedAt
	if rejoinedAt.IsZero() {
		// we will merge in the NodeRejoin event handler
		t.log.Tracef("not rejoined yet, defer merge peer stopped")
		return
	}
	if _, ok := t.instStatus[t.localhost]; !ok {
		t.log.Tracef("local instance status is not evaluated yet, defer merge peer stopped")
		return
	}
	if t.isStopped() {
		done("local instance is already flagged stopped")
		return
	}
	leftAt := t.nodeStatus[t.localhost].LeftAt
	for peer, peerStatus := range t.instStatus {
		if peer == t.localhost {
			continue
		}
		if peerStatus.StoppedAt.After(leftAt) && peerStatus.StoppedAt.Before(rejoinedAt) {
			t.isPeerStoppedMerged = true
			msg := fmt.Sprintf("flag %s instance stopped because peer %s instance was stopped while this daemon was down", t.path, peer)
			if err := t.setStopped(); err != nil {
				t.log.Errorf("%s: %s", msg, err)
			} else {
				t.log.Infof(msg)
			}
			return
		}
	}
	if len(t.instStatus) == len(t.scopeNodes) {
		done("no peer instance was stopped while this daemon was down")
		return
	}
	if time.Now().After(rejoinedAt.Add(2 * time.Minute)) {
		done("peer instances status still missing 2 minutes after rejoin")
		return
	}
}

func (t *Manager) onNodeRejoin(c *msgbus.NodeRejoin) {
	t.mergePeerFrozen()
	t.mergePeerStopped()
}

func (t *Manager) setNextPendingOrchestration() {
	t.orchestrationPending = &msgbus.ObjectOrchestrationEnd{
		Msg:                   pubsub.Msg{},
		Node:                  t.localhost,
		Path:                  t.path,
		ID:                    t.state.OrchestrationID.String(),
		GlobalExpect:          t.state.GlobalExpect,
		GlobalExpectUpdatedAt: t.state.GlobalExpectUpdatedAt,
	}
}

func (t *Manager) publishOrchestrationAccepted() {
	t.publisher.Pub(&msgbus.ObjectOrchestrationAccepted{
		Msg:                   pubsub.Msg{},
		Node:                  t.localhost,
		Path:                  t.path,
		ID:                    t.state.OrchestrationID.String(),
		GlobalExpect:          t.state.GlobalExpect,
		GlobalExpectUpdatedAt: t.state.GlobalExpectUpdatedAt,
	}, t.pubLabels...)
}

func (t *Manager) publishOrchestrationAborted() {
	if t.orchestrationAborted != nil {
		t.log.Tracef("publish aborted orchestration %s:%s", t.orchestrationAborted.GlobalExpect, t.orchestrationAborted.ID)
		t.publisher.Pub(t.orchestrationAborted, t.pubLabels...)
		t.orchestrationAborted = nil
	}
}

func (t *Manager) publishOrchestrationEnded() {
	if t.orchestrationPending != nil {
		t.publisher.Pub(t.orchestrationPending, t.pubLabels...)
		t.orchestrationPending = nil
	}
}

// abortPendingNotEndedByDeletion marks aborted the pending orchestration the
// deletion of the instance monitor does not end, before the deletion carries
// it: only a delete or a purge ends with the instance gone. An orchestration accepted in the moment between the end of
// a purge and the deletion of its instance monitor did not run, and its
// requester is told so rather than told it ended.
func (t *Manager) abortPendingNotEndedByDeletion() {
	if t.orchestrationPending == nil || t.endWithDeletion {
		return
	}
	switch t.orchestrationPending.GlobalExpect {
	case instance.MonitorGlobalExpectDeleted, instance.MonitorGlobalExpectPurged:
		// The monitor can go before it saw the deletion it asked for.
		return
	}
	t.orchestrationPending.Aborted = true
}

// savePendingOrchestration is called to save any pending accepted orchestration
// before orchestrationPending resets.
// Value is saved to orchestrationAborted with Aborted value set to true.
// Any previous pending orchestrationAborted is published immediately before orchestrationAborted resets.
func (t *Manager) savePendingOrchestration() {
	if t.orchestrationPending != nil {
		t.publishOrchestrationAborted()
		t.orchestrationAborted = t.orchestrationPending
		t.orchestrationAborted.Aborted = true
		t.orchestrationPending = nil
	}
}

// extractIP extracts just the IP address from various formats (CIDR, with port, plain IP)
func extractIP(addr string) string {
	if host, _, err := net.SplitHostPort(addr); err == nil {
		return host
	}
	if ip, _, err := net.ParseCIDR(addr); err == nil {
		return ip.String()
	}
	return addr
}

// checkResourceForIPMatch checks if any resource has a matching IP address and triggers status refresh if found
func (t *Manager) checkResourceForIPMatch(ip string, linkName string, eventType string) {
	// Get local instance status
	instStatus, ok := t.instStatus[t.localhost]
	if !ok {
		t.log.Tracef("no local instance status found for IP address %s event", eventType)
		return
	}

	// Check if any resource has a matching IP address
	for rid, rstat := range instStatus.Resources {
		if slices.Contains(rstat.IPAddrs(), ip) {
			t.log.Infof("IP address %s on link %s, matching resource %s - schedule a status refresh", ip, linkName, rid)
			t.scheduleEventRefresh(fmt.Sprintf("ip address %s %s", ip, eventType))
			return
		}
	}

	t.log.Tracef("no resource found with IP address %s on link %s", ip, linkName)
}

// onNetIPAddrAdded is called when a network IP address is added to a link.
// It checks if any instance resource has a matching IP address in its info,
// and if so, triggers a status refresh to update the resource status.
func (t *Manager) onNetIPAddrAdded(c *msgbus.NetIPAddrAdded) {
	// Only handle events for the localhost
	if c.Node != t.localhost {
		return
	}
	if !t.canRefreshOnEvent() {
		return
	}

	ip := extractIP(c.Address)
	t.checkResourceForIPMatch(ip, c.LinkName, "added")
}

// onNetIPAddrDeleted is called when a network IP address is deleted from a link.
// It checks if any instance resource has a matching IP address in its info,
// and if so, triggers a status refresh to update the resource status.
func (t *Manager) onNetIPAddrDeleted(c *msgbus.NetIPAddrDeleted) {
	// Only handle events for the localhost
	if c.Node != t.localhost {
		return
	}
	if !t.canRefreshOnEvent() {
		return
	}

	ip := extractIP(c.Address)
	t.checkResourceForIPMatch(ip, c.LinkName, "deleted")
}

// checkResourceForMountMatch checks if any resource has a matching mount point
func (t *Manager) checkResourceForMountMatch(mountPoint string, fsType string, eventType string) {
	// Get local instance status
	instStatus, ok := t.instStatus[t.localhost]
	if !ok {
		t.log.Tracef("no local instance status found for filesystem %s event", eventType)
		return
	}

	// Check if any resource has a matching mount point
	for rid, rstat := range instStatus.Resources {
		if mnt, ok := rstat.Info["mnt"]; ok {
			// mnt can be a string, convert to string for comparison
			var mntStr string
			switch v := mnt.(type) {
			case string:
				mntStr = v
			default:
				mntStr = fmt.Sprintf("%v", v)
			}

			if mntStr == mountPoint {
				t.log.Infof("filesystem %s event on mount point %s, matching resource %s - schedule a status refresh", eventType, mountPoint, rid)
				t.scheduleEventRefresh(fmt.Sprintf("mount point %s %s", mountPoint, eventType))
				return
			}
		}
	}

	t.log.Tracef("no resource found with mount point %s", mountPoint)
}

// onFSMounted is called when a filesystem is mounted.
// It checks if any instance resource has a matching mount point in its info,
// and if so, triggers a status refresh to update the resource status.
func (t *Manager) onFSMounted(c *msgbus.FSMounted) {
	// Only handlgoinge events for the localhost
	if c.Node != t.localhost {
		return
	}
	if !t.canRefreshOnEvent() {
		return
	}
	t.checkResourceForMountMatch(c.MountPoint, c.FSType, "mounted")
}

// onFSUmounted is called when a filesystem is unmounted.
// It checks if any instance resource has a matching mount point in its info,
// and if so, triggers a status refresh to update the resource status.
func (t *Manager) onFSUmounted(c *msgbus.FSUmounted) {
	// Only handle events for the localhost
	if c.Node != t.localhost {
		return
	}
	if !t.canRefreshOnEvent() {
		return
	}
	t.checkResourceForMountMatch(c.MountPoint, c.FSType, "unmounted")
}

// onFSRemounted is called when a filesystem is remounted.
// It checks if any instance resource has a matching mount point in its info,
// and if so, triggers a status refresh to update the resource status.
func (t *Manager) onFSRemounted(c *msgbus.FSRemounted) {
	// Only handle events for the localhost
	if c.Node != t.localhost {
		return
	}
	if !t.canRefreshOnEvent() {
		return
	}
	t.checkResourceForMountMatch(c.MountPoint, c.FSType, "remounted")
}

// onDrbdResourceUpdated is called when the state of a drbd resource changed
// on the node, as a peer connected or a resync ended. It refreshes the
// status when a resource of the instance holds that drbd resource.
func (t *Manager) onDrbdResourceUpdated(c *msgbus.DrbdResourceUpdated) {
	if c.Node != t.localhost {
		return
	}
	t.refreshOnResourceEvent("disk.drbd", "res", c.Res, "drbd resource")
}

// onVirtDomainUpdated is called when a libvirt domain changed state on the
// node, as one its guest shut down or whose qemu died. It refreshes the
// status when a kvm resource of the instance is that domain.
func (t *Manager) onVirtDomainUpdated(c *msgbus.VirtDomainUpdated) {
	if c.Node != t.localhost {
		return
	}
	t.refreshOnResourceEvent("container.kvm", "name", c.Name, "libvirt domain")
}

// onContainerUpdated is called when a podman or docker container changed
// state on the node, as one whose process exited. It refreshes the status
// when a container resource of the engine of the instance is that container.
func (t *Manager) onContainerUpdated(c *msgbus.ContainerUpdated) {
	if c.Node != t.localhost {
		return
	}
	t.refreshOnResourceEvent(c.Type, "name", c.Name, "container")
}

// onImagePrefetchUpdated is called when the prefetch of an image failed on
// the node, or stopped failing. It refreshes the status when a resource of
// the instance pulls that image: its status warns of a missing image whose
// prefetch failed, and the warning shows and clears with the outcome
// instead of at the next scheduled status.
//
// The refresh is scheduled even while an action runs on an instance, as
// the one of an md array is: the prefetch is no doing of the action, and the
// refresh timer defers it until no action runs.
func (t *Manager) onImagePrefetchUpdated(c *msgbus.ImagePrefetchUpdated) {
	if c.Node != t.localhost || t.instConfig.ActorConfig == nil {
		return
	}
	for rid, rcfg := range t.instConfig.Resources {
		if rcfg.Pull != nil && *rcfg.Pull == c.Pull {
			t.log.Infof("the prefetch of %s is %s, matching resource %s - schedule a status refresh", c.Pull, c.State, rid)
			t.scheduleEventRefresh("the prefetch of " + c.Pull.Image + " is " + c.State)
			return
		}
	}
}

// onMdArrayUpdated schedules a status refresh when the instance holds the md
// array of the node that changed state: an md resource whose status info
// names it, as "md127", or tells its uuid, as for an array assembled outside
// of the agent while its resource was down. An event naming no array, as one of an array that
// resynced whole between two reads of the monitor, is taken by an md
// resource whose status tells a warning, as resyncing, which may be stale: a
// clean one has nothing to learn from it.
//
// The refresh is scheduled even while an action runs on an instance: the
// event is often the end of a resync an action started, a few seconds after
// it, while a peer still provisions. The refresh timer defers it until no
// action runs, and replays it then, where dropping it left the status
// "resyncing" until the next scheduled status.
func (t *Manager) onMdArrayUpdated(c *msgbus.MdArrayUpdated) {
	if c.Node != t.localhost {
		return
	}
	instStatus, ok := t.instStatus[t.localhost]
	if !ok {
		return
	}
	for rid, rstat := range instStatus.Resources {
		if rstat.Type != mdDriverType {
			continue
		}
		var what string
		if c.Name == "" {
			if !hasWarning(rstat) {
				continue
			}
			what = "md arrays changed"
		} else {
			dev, _ := rstat.Info["dev"].(string)
			uuid, _ := rstat.Info["uuid"].(string)
			if dev != c.Name && (c.UUID == "" || uuid != c.UUID) {
				continue
			}
			what = "md array " + c.Name + " changed"
		}
		t.log.Infof("%s, matching resource %s - schedule a status refresh", what, rid)
		t.scheduleEventRefresh(what)
		return
	}
}

// mdDriverType is the driver type of the md resources.
const mdDriverType = "disk.md"

// hasWarning says the status of the resource tells a warning or an error.
func hasWarning(rstat resource.Status) bool {
	for _, entry := range rstat.Log {
		if entry.Level == resource.WarnLevel || entry.Level == resource.ErrorLevel {
			return true
		}
	}
	return false
}

// refreshOnResourceEvent schedules a status refresh when a resource of the
// instance of driverType is the one an event of the node names, by the value
// of its status info infoKey, as the drbd resource of a disk.drbd. what names
// the thing in the log.
func (t *Manager) refreshOnResourceEvent(driverType, infoKey, value, what string) {
	if !t.canRefreshOnEvent() {
		return
	}
	instStatus, ok := t.instStatus[t.localhost]
	if !ok {
		return
	}
	for rid, rstat := range instStatus.Resources {
		if rstat.Type != driverType {
			continue
		}
		if v, ok := rstat.Info[infoKey].(string); ok && v == value {
			t.log.Infof("%s %s changed, matching resource %s - schedule a status refresh", what, value, rid)
			t.scheduleEventRefresh(what + " " + value + " changed")
			return
		}
	}
}

// canRefreshOnEvent says whether a system event touching a resource of the
// instance, as a mount or an address, is worth a status refresh.
//
// It is not while an action of the object runs, here or on a peer. The
// action evaluates the status it ends on, and the event is likely its own
// doing, read half way: a live move mounts the dataset on the destination
// before the container gets there, and the status read then has the instance
// warn with the move still in flight, which the orchestration placing the
// object here takes for a start it can not make.
func (t *Manager) canRefreshOnEvent() bool {
	if t.state.State.IsDoing() {
		return false
	}
	for _, instMon := range t.instMonitor {
		if instMon.State.IsDoing() {
			return false
		}
	}
	return true
}

// releaseRemovedAddresses releases the addresses this node holds for the
// resources the configuration update took away, which no unprovision released:
// a section removed is not unprovisioned. It runs aside, the allocator stores
// being files.
func (t *Manager) releaseRemovedAddresses(prev, next instance.Config) {
	if prev.ActorConfig == nil || next.ActorConfig == nil {
		return
	}
	removed := false
	for rid := range prev.Resources {
		if _, ok := next.Resources[rid]; !ok {
			removed = true
			break
		}
	}
	if !removed {
		return
	}
	rids := make(map[string]bool, len(next.Resources))
	for rid := range next.Resources {
		rids[rid] = true
	}
	// A resource still running holds its address on the node, root having
	// taken its section away all the same: releasing it would have the
	// address drawn for another resource while it is still configured.
	if st, ok := t.instStatus[t.localhost]; ok {
		for rid := range prev.Resources {
			if rstat, ok := st.Resources[rid]; ok && !rstat.Status.Is(status.Down, status.StandbyDown, status.NotApplicable) {
				rids[rid] = true
			}
		}
	}
	go func() {
		n, err := network.ReleaseRemoved(t.path, rids)
		if err != nil {
			t.log.Warnf("release the addresses of the resources removed from the configuration: %s", err)
		}
		if n > 0 {
			t.log.Infof("released %d address(es) of the resources removed from the configuration", n)
		}
	}()
}

// provisionDisabledRefusal says why an orchestration provisioning or freeing
// the instances is refused upfront, empty when it is not: a node evaluating
// provision=false, or unprovision=false, leaves its instance to the
// sysadmin, and the action would fail there, an exit code alone saying so.
//
// An instance the sysadmin already made, or freed, and declared so with
// --state-only, has nothing left to do: a purge of an object freed by hand
// goes on to its delete.
func (t *Manager) provisionDisabledRefusal(globalExpect instance.MonitorGlobalExpect) string {
	nodes := make([]string, 0)
	for node, cfg := range instance.ConfigData.GetByPath(t.path) {
		if cfg == nil || cfg.ActorConfig == nil {
			continue
		}
		st := instance.StatusData.GetByPathAndNode(t.path, node)
		switch globalExpect {
		case instance.MonitorGlobalExpectProvisioned:
			if cfg.ProvisionDisabled && (st == nil || st.Provisioned != provisioned.True) {
				nodes = append(nodes, node)
			}
		default:
			if cfg.UnprovisionDisabled && (st == nil || st.Provisioned != provisioned.False) {
				nodes = append(nodes, node)
			}
		}
	}
	if len(nodes) == 0 {
		return ""
	}
	sort.Strings(nodes)
	if globalExpect == instance.MonitorGlobalExpectProvisioned {
		return fmt.Sprintf("provision is disabled (provision=false) on %s: provision the resources by hand there, then declare it with 'instance provision --state-only'", strings.Join(nodes, ", "))
	}
	return fmt.Sprintf("unprovision is disabled (unprovision=false) on %s, where the instance is provisioned: unprovision the resources by hand there, then declare it with 'instance unprovision --state-only'", strings.Join(nodes, ", "))
}

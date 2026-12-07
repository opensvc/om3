package imon

import (
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/daemon/msgbus"
)

// isShuttingDownWithNode says the instance is asked to shut down by the
// daemon shutdown of its node, which the node announces shutting.
func (t *Manager) isShuttingDownWithNode() bool {
	return t.state.LocalExpect == instance.MonitorLocalExpectShutdown &&
		t.nodeMonitor[t.localhost].State == node.MonitorStateShutdownProgress
}

// takeShutdown prepares the instance for the daemon shutdown it is asked,
// whatever it was doing.
//
// The action running is left to end: its state is kept, and the shutdown
// starts from the state it ends on. Set idle under it, the shutdown ran
// along the action, whose end then wrote its state over the one of the
// shutdown. An action the monitor runs holds its loop, so the ask is read at
// its end, before or after the state it ends on: the state of an action seen
// here is the one of a command of the user, or of an action just ended.
//
// Any other state is one to shut down from: the wait or the step of an
// orchestration, which the node shutting down runs no more and would hold
// for good, the failure of a former action, or the result of a former
// shutdown, which says nothing of this one.
func (t *Manager) takeShutdown() {
	// The id of this shutdown is to be taken, and published, though the
	// instance is found as the shutdown wants it: its requester counts
	// the monitors carrying its id only.
	t.change = true
	// The done of the orchestration dropped is not the one of the
	// shutdown, which takes its id.
	t.state.OrchestrationIsDone = false
	t.shutdownFromBusy = !shutdownTrustsStatus(t.state.State)
	if t.state.State.IsDoing() {
		t.log.Infof("shutdown asked while %s: wait for the end of the action", t.state.State)
		return
	}
	if t.state.State != instance.MonitorStateIdle {
		t.log.Infof("shutdown asked while %s: set instance monitor state %s -> %s", t.state.State, t.state.State, instance.MonitorStateIdle)
		t.state.State = instance.MonitorStateIdle
	}
	t.clearPending()
}

// shutdownTrustsStatus says the status held of an instance asked to shut down
// in state is the one to decide on: no action of the instance runs in that
// state, nor just ended.
//
// Idle and the state a former shutdown left are such states, and so are the
// ready period and the waits of an orchestration, which the monitor entered
// on the status held and runs no action in. The instance found down there is
// shut down already: its shutdown action ran the stop of the resources
// with no status, as an app with no check, a second time. The agent of a
// container, whose host just stopped its resources before the container, was
// asked so in the ready period of its own ha start, and ran their stop
// again, the address of the container gone.
//
// The state of an action, and the ones an action ends on, are not: the
// status the action ended with may not be read yet.
func shutdownTrustsStatus(state instance.MonitorState) bool {
	return state.IsOneOf(
		instance.MonitorStateIdle,
		instance.MonitorStateShutdownSuccess,
		instance.MonitorStateReady,
		instance.MonitorStateWaitChildren,
		instance.MonitorStateWaitParents,
		instance.MonitorStateWaitPriors,
		instance.MonitorStateWaitLeader,
		instance.MonitorStateWaitNonLeader,
		instance.MonitorStateWaitSyncs,
		instance.MonitorStateWaitDestination,
		instance.MonitorStateWaitFiles,
		instance.MonitorStateWaitAffinity,
	)
}

// orchestrateLocalExpectShutdown handles orchestration for local expect
// shutdown with following possible state transitions:
//
//	  from state 'idle':
//		   -> 'shutdown' if already shutdown (done)
//	    or
//		   -> 'wait children' if children are not yet shutdown
//	    or
//		   -> 'shutting' (crmShutdown is running) if not already shutdown and
//		      children are shutdown
//	  from state 'wait children':
//		   -> 'idle' if all children are shutdown
//	    or
//		   => 'wait children' if children are not yet shutdown
//	  from state 'shutting':
//		   -> 'shutdown' if crmShutdown succeed (done)
//	    or
//		   -> 'shutdown failed' if crmShutdown fails (done)
//	  from state 'shutdown':
//		   => 'shutdown' no change (done)
//	  from the state of an action running, as 'starting':
//		   => no change until the action ends
//	  from any other state, as the one an action ended on:
//		   as from state 'idle'
func (t *Manager) orchestrateLocalExpectShutdown() {
	t.log.Tracef("orchestrateLocalExpectShutdown from state %s", t.state.State)
	switch t.state.State {
	case instance.MonitorStateShutdownSuccess:
		// already in expected state, no more actions
	case instance.MonitorStateIdle:
		t.doShutdown()
	case instance.MonitorStateWaitChildren:
		t.setWaitChildren()
	case instance.MonitorStateShutdownFailure:
		// wait for clear or abort
	default:
		if t.state.State.IsDoing() {
			// The action running when the shutdown was asked, a
			// shutdown included, is not interrupted: its end
			// orchestrates again, from the state it ends on.
			t.log.Tracef("shutdown waits for the end of the action: %s", t.state.State)
			return
		}
		// The state the action running when the shutdown was asked
		// ended on, as started or start failed.
		t.doShutdown()
	}
}

func (t *Manager) doShutdown() {
	// An instance asked during an action, or in the state one ended on,
	// is shut down whatever its status held: the one the action ended
	// with may not be read yet, and the instance down before its start
	// was said shut down, the daemon stopped under it up.
	if !t.shutdownFromBusy && t.isLocalShutdown() {
		t.log.Infof("shutdown reached")
		t.transitionTo(instance.MonitorStateShutdownSuccess)
		return
	}
	if t.setWaitChildren() {
		return
	}
	t.queueAction(t.crmShutdown, instance.MonitorStateShutdownProgress, instance.MonitorStateShutdownSuccess, instance.MonitorStateShutdownFailure)
}

// shutdownChildren returns, of the children given, the ones the daemon
// shutdown of the node waits for, with the avail status of their instance on
// this node, as v2 did: the shutdown of a node depends on this node alone.
//
// A relation to a whole object reads the avail status of the object, which
// its instances on the peers make too: a child up on another node held the
// shutdown of this one until its duration failed it. Its local instance is
// read instead, and a child with no instance here is not waited for, as the
// instance on another node a relation names: neither is shut down by this
// shutdown, and neither uses what the local instance holds.
//
// The teardown waits of the orchestration the shutdown dropped, as a purge,
// do not apply either: a shutdown stops the instance, which a child down
// and still provisioned does not hold.
func (t *Manager) shutdownChildren(children map[string]status.T) map[string]status.T {
	local := make(map[string]status.T, len(children))
	for relation, availStatus := range children {
		p, nodename, err := naming.Relation(relation).Split()
		if err != nil {
			continue
		}
		switch nodename {
		case t.localhost:
			local[relation] = availStatus
		case "":
			if st := instance.StatusData.GetByPathAndNode(p, t.localhost); st != nil {
				local[p.String()+"@"+t.localhost] = st.Avail
			}
		default:
			t.log.Tracef("child %s is on another node: not waited for by the shutdown", relation)
		}
	}
	return local
}

// isShutdownWaitingLocalChild says the update of the status of a child object
// comes from its instance on this node, while the daemon shutdown waits for
// the children: the avail status of the object may not change with the one of
// this instance, as when another instance is up, so the change of the
// relation is not what orchestrates again.
func (t *Manager) isShutdownWaitingLocalChild(c *msgbus.ObjectStatusUpdated) bool {
	if t.state.State != instance.MonitorStateWaitChildren || !t.isShuttingDownWithNode() {
		return false
	}
	if _, ok := t.state.Children[c.Path.String()]; !ok {
		return false
	}
	switch srcEv := c.SrcEv.(type) {
	case *msgbus.InstanceStatusUpdated:
		return srcEv.Node == t.localhost
	case *msgbus.InstanceStatusDeleted:
		return srcEv.Node == t.localhost
	}
	return false
}

func (t *Manager) isLocalShutdown() bool {
	return t.instStatus[t.localhost].Avail.Is(status.Down, status.StandbyDown)
}

package imon

import (
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/status"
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
	// The status held of an instance found down in the state a former
	// shutdown left is trusted too: no action ran since.
	t.shutdownFromBusy = !t.state.State.IsOneOf(instance.MonitorStateIdle, instance.MonitorStateShutdownSuccess)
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
	// An instance asked while busy is shut down whatever its status held:
	// the one the action running then ended with may not be read yet, and
	// the instance down before its start was said shut down, the daemon
	// stopped under it up. The shutdown of an instance down changes nothing.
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

func (t *Manager) isLocalShutdown() bool {
	return t.instStatus[t.localhost].Avail.Is(status.Down, status.StandbyDown)
}

package imon

import (
	"slices"
	"strings"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/status"
)

func (t *Manager) orchestrateFailoverPlacedStart() {
	switch t.state.State {
	case instance.MonitorStateIdle, instance.MonitorStateUnfreezeSuccess:
		t.orchestrateFailoverPlacedStartFromIdle()
	case instance.MonitorStateStartSuccess:
		t.orchestrateFailoverPlacedStartFromStarted()
	case instance.MonitorStateStopSuccess:
		t.orchestrateFailoverPlacedStartFromStopped()
	case instance.MonitorStateStartFailure, instance.MonitorStateEvicted:
		t.orchestratePlacedFromStartFailed()
	case instance.MonitorStatePrepareFailure:
		t.done()
	case instance.MonitorStatePrepareProgress:
	case instance.MonitorStateUnfreezeProgress:
	case instance.MonitorStateFreezeProgress:
	case instance.MonitorStateStopProgress:
	case instance.MonitorStateStartProgress:
	case instance.MonitorStateWaitParents:
		t.orchestratePlacedAtSetWaitParents()
	case instance.MonitorStateWaitFiles:
		t.orchestrateFailoverPlacedStartFromStopped()
	default:
		t.log.Errorf("don't know how to orchestrate placed start from %s", t.state.State)
	}
}

// orchestratePlacedAtSetWaitParents return true if the caller must not
// move forward to starting the instance.
func (t *Manager) orchestratePlacedAtSetWaitParents() bool {
	if t.isAnyParentWaitingChilren() {
		return true
	}
	return t.setWaitParents()
}

func (t *Manager) orchestrateFlexPlacedStart() {
	switch t.state.State {
	case instance.MonitorStateIdle, instance.MonitorStateUnfreezeSuccess:
		t.orchestrateFlexPlacedStartFromIdle()
	case instance.MonitorStateStartSuccess:
		t.orchestrateFlexPlacedStartFromStarted()
	case instance.MonitorStateStopSuccess:
		t.transitionTo(instance.MonitorStateIdle)
	case instance.MonitorStateStartFailure, instance.MonitorStateEvicted:
		t.orchestratePlacedFromStartFailed()
	case instance.MonitorStateUnfreezeProgress:
	case instance.MonitorStateFreezeProgress:
	case instance.MonitorStateStopProgress:
	case instance.MonitorStateStartProgress:
	case instance.MonitorStateWaitParents:
		t.orchestratePlacedAtSetWaitParents()
	case instance.MonitorStateWaitFiles:
		t.placedStart()
	default:
		t.log.Errorf("don't know how to orchestrate placed start from %s", t.state.State)
	}
}

func (t *Manager) orchestrateFailoverPlacedStop() {
	switch t.state.State {
	case instance.MonitorStateIdle, instance.MonitorStateUnfreezeSuccess:
		t.placedStop()
	case instance.MonitorStateStartSuccess:
		// Started meanwhile, by a start begun before this instance knew it
		// was not the one to run the object: idle once its status says
		// it is up, to be stopped then.
		if t.isLocalStarted() {
			t.transitionTo(instance.MonitorStateIdle)
		}
	case instance.MonitorStateStopFailure:
		t.orchestratePlacedStopFromStopFailure()
	case instance.MonitorStateStopSuccess:
		t.donePlacedStop()
	case instance.MonitorStateReady:
		t.transitionTo(instance.MonitorStateIdle)
	case instance.MonitorStateStartFailure, instance.MonitorStateEvicted:
		t.orchestratePlacedFromStartFailed()
	case instance.MonitorStateUnfreezeProgress:
	case instance.MonitorStateFreezeProgress:
	case instance.MonitorStateStopProgress:
	case instance.MonitorStateStartProgress:
	case instance.MonitorStateWaitChildren:
		t.setWaitChildren()
	case instance.MonitorStateWaitSyncs:
		if !t.setWaitSyncs() {
			t.placedStop()
		}
	case instance.MonitorStateWaitDestination:
		t.placedStop()
	case instance.MonitorStateWaitDestinationFailure:
	default:
		t.log.Errorf("don't know how to orchestrate placed stop from %s", t.state.State)
	}
}

func (t *Manager) orchestrateFlexPlacedStop() {
	switch t.state.State {
	case instance.MonitorStateIdle, instance.MonitorStateUnfreezeSuccess:
		t.placedStop()
	case instance.MonitorStateStartSuccess:
		// Started meanwhile, by a start begun before this instance knew it
		// was not the one to run the object: idle once its status says
		// it is up, to be stopped then.
		if t.isLocalStarted() {
			t.transitionTo(instance.MonitorStateIdle)
		}
	case instance.MonitorStateStopFailure:
		t.orchestratePlacedStopFromStopFailure()
	case instance.MonitorStateStopSuccess:
		t.donePlacedStop()
	case instance.MonitorStateReady:
		t.transitionTo(instance.MonitorStateIdle)
	case instance.MonitorStateStartFailure, instance.MonitorStateEvicted:
		t.orchestratePlacedFromStartFailed()
	case instance.MonitorStateUnfreezeProgress:
	case instance.MonitorStateFreezeProgress:
	case instance.MonitorStateStopProgress:
	case instance.MonitorStateStartProgress:
	case instance.MonitorStateWaitChildren:
		t.setWaitChildren()
	case instance.MonitorStateWaitSyncs:
		if !t.setWaitSyncs() {
			t.placedStop()
		}
	case instance.MonitorStateWaitDestination:
		t.placedStop()
	case instance.MonitorStateWaitDestinationFailure:
	default:
		t.log.Errorf("don't know how to orchestrate placed stop from %s", t.state.State)
	}
}

func (t *Manager) getPlacedAtDestination() ([]string, bool) {
	options, ok := t.state.GlobalExpectOptions.(instance.MonitorGlobalExpectOptionsPlacedAt)
	if !ok {
		return nil, ok
	}
	return options.Destination, true
}

func (t *Manager) getPlacedAtLive() bool {
	options, ok := t.state.GlobalExpectOptions.(instance.MonitorGlobalExpectOptionsPlacedAt)
	if !ok {
		return false
	}
	return options.Live
}

func (t *Manager) orchestratePlacedAt() {
	dstNodes, ok := t.getPlacedAtDestination()
	if !ok {
		t.log.Errorf("missing placed@ destination")
		return
	}
	if slices.Contains(dstNodes, t.localhost) {
		t.orchestratePlacedStart()
	} else {
		t.orchestratePlacedStop()
	}
}

func (t *Manager) doPlacedStart() {
	t.queueAction(t.crmStart, instance.MonitorStateStartProgress, instance.MonitorStateStartSuccess, instance.MonitorStateStartFailure)
}

func (t *Manager) placedStart() {
	if t.orchestratePlacedAtSetWaitParents() {
		return
	}

	instStatus := t.instStatus[t.localhost]
	switch instStatus.Avail {
	case status.Down, status.StandbyDown, status.StandbyUp:
		if t.setWaitFiles() {
			return
		}
		t.doPlacedStart()
	case status.Up, status.Warn:
		t.skipPlacedStart()
	default:
		return
	}
}

func (t *Manager) placedStop() {
	if t.setWaitChildren() {
		return
	}

	instStatus := t.instStatus[t.localhost]
	switch instStatus.Avail {
	case status.Down, status.StandbyDown, status.StandbyUp:
		t.skipPlacedStop()
	case status.Up, status.Warn:
		t.doPlacedStop()
	default:
		return
	}
}

func (t *Manager) doPlacedStop() {
	if t.setWaitDestination() {
		return
	}
	if t.setWaitSyncs() {
		return
	}
	t.createPendingWithDuration(stopDuration)
	t.disableMonitor("orchestrate placed stopping")
	dst, ok := t.getPlacedAtDestination()
	if t.getPlacedAtLive() {
		if ok && len(dst) == 1 {
			t.queueAction(t.crmStopMoveToFunc(dst[0]), instance.MonitorStateStopProgress, instance.MonitorStateStopSuccess, instance.MonitorStateStopFailure)
		} else {
			// not possible: blocked by the SetInstanceMonitor event handler in imon
			t.log.Errorf("FIXME: live migration is not possible with multiple destinations (%s)", dst)
			t.transitionTo(instance.MonitorStateStopFailure)
		}
	} else if ok && len(dst) > 0 {
		// The destination starts on its copy of the data: the source sends
		// what its syncs hold once stopped, so the writes since the last
		// sync are not lost.
		t.queueAction(t.crmStopSyncToFunc(dst), instance.MonitorStateStopProgress, instance.MonitorStateStopSuccess, instance.MonitorStateStopFailure)
	} else {
		t.queueAction(t.crmStop, instance.MonitorStateStopProgress, instance.MonitorStateStopSuccess, instance.MonitorStateStopFailure)
	}
}

func (t *Manager) skipPlacedStop() {
	t.loggerWithState().Infof("instance is already down")
	t.change = true
	t.state.State = instance.MonitorStateStopSuccess
	t.clearPending()
}

func (t *Manager) skipPlacedStart() {
	t.loggerWithState().Infof("instance is already up")
	t.change = true
	t.state.State = instance.MonitorStateStartSuccess
	t.clearPending()
}

// orchestratePlacedStopFromStopFailure ends the stop half of a placement
// whose stop failed.
//
// An instance down is stopped all the same. An instance up, all of it, is the
// one the orchestration found: the stop failed before it stopped anything, or
// rolled back what it did, as a live move refused by the destination, and the
// instance goes back to idle with its monitoring and its resource restarts on.
// Left in stop failed with them off, it ran outside of the daemon's care: a
// crash of the guest was not restarted, nor the instance started anew.
//
// It keeps its stop failed state until the orchestration ends, which is what
// tells every node the orchestration failed, the end of an orchestration
// being read from the state the instances drop its id with, and goes back to
// idle right after (see endOrchestration).
//
// An instance partly up is a stop failed half way, left to the operator, the
// monitoring off.
//
// An instance stdby up is not read as stopped here, where a restart does (see
// orchestrateRestartedOnStopFailed): it is the shape of the instances sending
// their files to the destination once stopped, from a standby mount, and a
// stop failing there may be that final sync failing, the start back of the
// instance failing too. Going on would start the destination on the older
// copy of the data: the placement ends failed, the operator to decide.
func (t *Manager) orchestratePlacedStopFromStopFailure() {
	instStatus := t.instStatus[t.localhost]
	switch instStatus.Avail {
	case status.Down, status.StandbyDown:
		t.loggerWithState().Infof("instance is down, clear stop failed")
		t.change = true
		t.state.State = instance.MonitorStateStopSuccess
		t.clearPending()
	case status.Up:
		t.loggerWithState().Warnf("orchestration %s stop fails, the instance is still up: back to idle when the orchestration ends",
			t.state.GlobalExpect)
		t.stopRefusedForSyncs = false
		t.idleAfterOrchestration = true
		t.done()
		t.clearPending()
	default:
		t.loggerWithState().Warnf("orchestration %s stop fails, set done: state is %s with avail %s",
			t.state.GlobalExpect, t.state.State, instStatus.Avail)
		t.resumeMonitorIfStopRefused()
		t.done()
		t.clearPending()
	}
}

// donePlacedStop ends the stop half of a placed orchestration, once the
// instance status says it stopped (see waitPlacedStopStatus). It says
// nothing about the flag a stop the operator asked for raises: a placed
// object is still wanted up, just somewhere else.
func (t *Manager) donePlacedStop() {
	if !t.isLocalStopped() {
		t.waitPlacedStopStatus()
		return
	}
	t.stopPlacedStatusWait(&t.placedStopWait)
	t.doneAndIdle()
	t.clearPending()
}

// orchestrateFailoverPlacedStartFromIdle starts the local instance of a
// failover object a user asked to be placed here.
//
// A frozen instance takes part in it like any other, and the freeze is left
// as it was found: the request was to place the object, not to thaw it. This
// used to unfreeze first, which is neither honouring the request nor refusing
// it, and silently discarded what the operator had set.
func (t *Manager) orchestrateFailoverPlacedStartFromIdle() {
	instStatus := t.instStatus[t.localhost]
	switch instStatus.Avail {
	case status.Up:
		t.transitionTo(instance.MonitorStateStartSuccess)
	default:
		// A replicated disk left behind is reconnected now, for the resync
		// to run while the source does: the source waits for it before it
		// stops (see setWaitDestination).
		if paths := t.resyncBlockerPaths(); len(paths) > 0 {
			t.log.Infof("prepare the start: standby start %s to resync: %s", strings.Join(paths, ","), strings.Join(t.blockerReasons([]string{t.localhost}), "; "))
			t.queueAction(t.crmPrepareFunc(paths), instance.MonitorStatePrepareProgress, instance.MonitorStateStopSuccess, instance.MonitorStatePrepareFailure)
			return
		}
		t.transitionTo(instance.MonitorStateStopSuccess)
	}
}

func (t *Manager) orchestrateFailoverPlacedStartFromStopped() {
	if len(t.resyncBlockerPaths()) > 0 {
		// The source waits for these blockers to go: the status read again
		// says when, as the resync of a volume refreshes the status of the
		// volume, not the one of this object.
		t.scheduleEventRefresh("start blockers")
	}
	switch t.objStatus.Avail {
	case status.NotApplicable, status.Undef:
		t.startedClearIfReached()
	case status.Down:
		t.stopPlacedStatusWait(&t.placedGiveUpWait)
		t.placedStart()
	case status.Warn, status.Up, status.StandbyUp:
		if !t.orchestrationIsDoneOnPeers() {
			return
		}
		if !t.isUpOnPeers() {
			// The object is up here, or partly: a live move brings the
			// container here running, with no start, and the source
			// stopped what it left behind. What is left to do is the
			// local instance's to say.
			t.stopPlacedStatusWait(&t.placedGiveUpWait)
			t.placedStartAfterMove()
			return
		}
		if t.waitPlacedGiveUp() {
			return
		}
		t.stopPlacedStatusWait(&t.placedGiveUpWait)
		t.loggerWithState().Warnf("orchestration %s start fails, set done and idle: all peer orchestrations are done but object avail is %s",
			t.state.GlobalExpect, t.objStatus.Avail)
		t.transitionTo(instance.MonitorStateIdle)
		t.done()
		t.clearPending()
	default:
		return
	}
}

// isUpOnPeers says whether a peer holds the object up, its instance up or
// partly up. A standby up is not: a standby resource is up on every node.
func (t *Manager) isUpOnPeers() bool {
	for nodename, instStatus := range t.instStatus {
		if nodename == t.localhost {
			continue
		}
		if instStatus.Avail.Is(status.Up, status.Warn) {
			return true
		}
	}
	return false
}

// placedStartAfterMove ends a placement the source handed the object over
// to this node for. An instance up is done. One partly up, as read in the
// middle of a live move, is started: a start leaves alone what runs, and
// ends on a status read once everything has landed.
func (t *Manager) placedStartAfterMove() {
	if t.orchestratePlacedAtSetWaitParents() {
		return
	}
	if t.instStatus[t.localhost].Avail.Is(status.Up) {
		t.skipPlacedStart()
		return
	}
	if t.setWaitFiles() {
		return
	}
	t.doPlacedStart()
}

func (t *Manager) orchestrateFailoverPlacedStartFromStarted() {
	t.startedClearIfReached()
}

// orchestrateFlexPlacedStartFromIdle starts the local instance of a flex
// object a user asked to be placed here, leaving the frozen flag as it was
// found.
func (t *Manager) orchestrateFlexPlacedStartFromIdle() {
	t.placedStart()
}

func (t *Manager) orchestrateFlexPlacedStartFromStarted() {
	t.startedClearIfReached()
}

func (t *Manager) orchestratePlacedFromStartFailed() {
	switch {
	/*
		case o.AllInstanceMonitorState(instance.MonitorStateStartFailure):
			o.loggerWithState().Info().Msgf("daemon: imon: %s: all instances are start failed -> set done", o.path)
			o.done()
			o.clearPending()
	*/
	case t.objStatus.Avail == status.Up:
		t.startedClearIfReached()
	default:
		t.loggerWithState().Infof("local instance is %s -> set done", t.state.State)
		t.done()
		t.clearPending()
	}
}

package imon

/*
   +------------------------------+
   |              idle            |
   +------------------------------+
      ^             |          |
      |             |          |
      |             |          |
      |             v          |
      |      +-------------+   |
      |      | wait priors |   |
      |      +-------------+   |
      |             |          |
      |             |          |
      |             |          |
      |             v          v
      |       +------------------+
      |       |   ready          |
      |       +------------------+
      |             |
      |             |
      |             |
      |             v
      |      +-------------+          +---------------+
      |      |   stopping  |--------->|  stop failed  |
      |      +-------------+          +---------------+
      |             |
      |             |
      |             |
      |             v
      |       +-----------+
      |       |  stopped  |      a forced restart shuts down instead, its
      |       +-----------+      standby resources too, and starts what it
      |             |            found up: all of an instance up, the standby
      |             |            resources of an instance stdby up.
      |             |
      |             v
      |      +------------+           +----------------+
      |      |  starting  |---------->|  start failed  |
      |      +------------+           +----------------+
      |             |
      |             |
      |             |
      |             v
      |      +-------------+
      +------|  restarted  |
             +-------------+

*/

import (
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/util/stringslice"
)

func (t *Manager) orchestrateRestarted() {
	switch t.state.State {
	case instance.MonitorStateIdle:
		t.orchestrateRestartedOnIdle()
	case instance.MonitorStateWaitPriors:
		t.orchestrateRestartedOnWaitPriors()
	case instance.MonitorStateReady:
		t.orchestrateRestartedOnReady()
	case instance.MonitorStateShutdownSuccess:
		t.orchestrateRestartedOnShutdown()
	case instance.MonitorStateStopSuccess:
		t.orchestrateRestartedOnStopped()
	case instance.MonitorStateRestarted:
		t.orchestrateRestartedOnRestarted()
	case instance.MonitorStateFreezeSuccess:
	case instance.MonitorStateFreezeProgress:
	case instance.MonitorStateRunning:
	case instance.MonitorStateStopProgress:
	case instance.MonitorStateShutdownProgress:
	case instance.MonitorStateStopFailure, instance.MonitorStateShutdownFailure:
		t.orchestrateRestartedOnStopFailed()
	case instance.MonitorStateStartProgress:
	case instance.MonitorStateStartFailure, instance.MonitorStateEvicted:
		t.orchestrateRestartedOnStartFailed()
	default:
		t.log.Errorf("don't know how to restart from %s", t.state.State)
	}
}

func (t *Manager) getPriors() []string {
	candidates := make([]string, 0)

	for _, candidate := range t.sortCandidates(t.scopeNodes) {
		if t.localhost == candidate {
			return candidates
		}
		candidates = append(candidates, candidate)
	}
	return candidates
}

func (t *Manager) restartedOptions() (options instance.MonitorGlobalExpectOptionsRestarted) {
	options, _ = t.state.GlobalExpectOptions.(instance.MonitorGlobalExpectOptionsRestarted)
	return
}

func (t *Manager) orchestrateRestartedOnIdle() {
	if instanceStatus, ok := t.instStatus[t.localhost]; ok {
		switch instanceStatus.Avail {
		case status.Warn, status.Up:
		case status.StandbyUp:
			if !t.restartedOptions().Force {
				t.log.Infof("local instance initial avail is %s and restart is not forced -> set done",
					instanceStatus.Avail)
				t.done()
				return
			}
		default:
			t.log.Infof("local instance initial avail is %s -> set done", instanceStatus.Avail)
			t.done()
			return
		}
	}

	t.priors = t.getPriors()
	priorsLength := len(t.priors)
	switch priorsLength {
	case 0:
		t.log.Infof("no prior instances, ready to restart")
		t.state.State = instance.MonitorStateReady
		t.change = true
	default:
		t.log.Infof("wait prior instance %s to be restarted", t.priors)
		t.state.State = instance.MonitorStateWaitPriors
		t.change = true
	}
}

func (t *Manager) orchestrateRestartedOnReady() {
	if instanceStatus, ok := t.instStatus[t.localhost]; ok {
		switch instanceStatus.Avail {
		case status.Warn, status.Up, status.StandbyUp:
			t.enableMonitor("all prior instances are restarted, ready to restart")
			t.createPendingWithDuration(stopDuration)
			if t.restartedOptions().Force {
				// The shutdown leaves stdby down the instance found up
				// and the one found stdby up: what to start after it
				// is decided here, from the avail it was found with.
				t.restartStandbyOnly = instanceStatus.Avail.Is(status.StandbyUp)
				t.queueAction(t.crmShutdown, instance.MonitorStateShutdownProgress, instance.MonitorStateShutdownSuccess, instance.MonitorStateShutdownFailure)
			} else {
				t.queueAction(t.crmStop, instance.MonitorStateStopProgress, instance.MonitorStateStopSuccess, instance.MonitorStateStopFailure)
			}
		default:
			t.log.Infof("all prior instances are restarted, local instance avail is %s -> done", instanceStatus.Avail)
			t.doneAndIdle()
		}
	}
}

func (t *Manager) orchestrateRestartedOnWaitPriors() {
	for _, nodename := range t.priors {
		instanceMonitor, ok := t.instMonitor[nodename]
		if !ok {
			t.log.Tracef("skip prior instance on %s: no instance monitor data", nodename)
			t.priors = stringslice.Remove(t.priors, nodename)
			continue
		}
		if instanceMonitor.OrchestrationIsDone && instanceMonitor.State.IsOneOf(instance.MonitorStatesFailure...) {
			// The restart is rolling for the object to stay up: the
			// instances after one that failed are left running, as v2
			// did, rather than taken down by the same failure.
			t.log.Infof("prior instance on %s is %s: local instance is not restarted -> set done", nodename, instanceMonitor.State)
			t.priors = []string{}
			t.doneAndIdle()
			return
		}
		if instanceMonitor.State == instance.MonitorStateRestarted || instanceMonitor.OrchestrationIsDone {
			continue
		}
		t.log.Tracef("prior instance on %s is not done nor restarted yet (%s), keep waiting", nodename, instanceMonitor.State)
		return
	}
	t.log.Infof("no prior instances, ready to restart")
	t.state.State = instance.MonitorStateReady
	t.change = true
	t.priors = []string{}
}

func (t *Manager) orchestrateRestartedOnStopped() {
	t.doTransitionAction(t.crmStart, instance.MonitorStateStartProgress, instance.MonitorStateRestarted, instance.MonitorStateStartFailure)
}

// orchestrateRestartedOnShutdown starts the instance a forced restart shut
// down.
//
// The force is for the standby resources to be restarted too, which a stop
// skips: the instance is started as the restart found it. One found up is
// started, all of it, as the local restart --force does and as v2 did: a
// start of its standby resources only left the others down, the object down
// on a restart said done. One found stdby up, as the instance of a failover
// object on the node not running it, gets its standby resources started, and
// no more: a start there would bring the object up on a second node.
func (t *Manager) orchestrateRestartedOnShutdown() {
	action := t.crmStart
	if t.restartStandbyOnly {
		action = t.crmStartStandby
	}
	t.doTransitionAction(action, instance.MonitorStateStartProgress, instance.MonitorStateRestarted, instance.MonitorStateStartFailure)
}

// orchestrateRestartedOnStopFailed ends the restart on the instance whose
// stop, or shutdown for a forced restart, failed.
//
// The instance monitor retries no failed action, so a restart that does not
// end on the failure never ends: its requester waited until someone aborted
// it, and was then told aborted, not failed. The failure state is kept, which
// is what tells every node the orchestration failed, the end of an
// orchestration being read from the state the instances drop its id with.
//
// An instance down is stopped all the same, and is started, as the stop half
// of a placement does (see orchestratePlacedStopFromStopFailure).
//
// Stdby up is where a stop leaves an instance with standby resources, which
// it skips, the others down: a stop that failed leaving it so did stop it,
// as isLocalStopped reads it. The start that follows runs on the same node
// and data, so nothing is lost by going on, unlike a placement, which hands
// the object over to another node. A shutdown stops the standby resources
// too, so stdby up is not where it ends, and its failure stands.
//
// Stdby down is the down of an instance with standby resources, all of them
// down as the others: it is what a shutdown leaves of the instances a forced
// restart is for, which are never plain down.
func (t *Manager) orchestrateRestartedOnStopFailed() {
	if t.state.OrchestrationIsDone {
		return
	}
	if t.restartWaitsStatusOfFailedAction() {
		return
	}
	avail := t.instStatus[t.localhost].Avail
	switch {
	case t.state.State == instance.MonitorStateStopFailure && avail.Is(status.Down, status.StandbyUp, status.StandbyDown):
		t.loggerWithState().Infof("instance is %s, whatever its stop reported -> start", avail)
		t.change = true
		t.state.State = instance.MonitorStateStopSuccess
	case t.state.State == instance.MonitorStateShutdownFailure && avail.Is(status.Down, status.StandbyDown):
		t.loggerWithState().Infof("instance is down, whatever its shutdown reported -> start")
		t.change = true
		t.state.State = instance.MonitorStateShutdownSuccess
	default:
		t.loggerWithState().Warnf("restart fails: instance is %s with avail %s -> set done", t.state.State, avail)
		t.done()
		t.clearPending()
	}
}

// orchestrateRestartedOnStartFailed ends the restart on the instance whose
// start failed, for the reason orchestrateRestartedOnStopFailed gives.
//
// A start can fail and leave the instance up anyway, a timeout on an object
// whose resources did come up being the plain case: the instance is
// restarted then, and ends as one whose start succeeded, its monitoring on.
// The started orchestration draws the same line in startedFromStartFailed.
func (t *Manager) orchestrateRestartedOnStartFailed() {
	if t.state.OrchestrationIsDone {
		return
	}
	if t.restartWaitsStatusOfFailedAction() {
		return
	}
	if t.state.State == instance.MonitorStateStartFailure && t.isLocalRestarted() {
		t.loggerWithState().Infof("instance is %s, whatever its start reported -> restarted", t.instStatus[t.localhost].Avail)
		t.change = true
		t.state.State = instance.MonitorStateRestarted
		t.orchestrateRestartedOnRestarted()
		return
	}
	t.loggerWithState().Warnf("restart fails: instance is %s -> set done", t.state.State)
	t.done()
	t.clearPending()
}

// restartWaitsStatusOfFailedAction says the status held of the local instance
// was taken before the action of the restart failed, and asks for a status
// refresh, once: the failure is judged on a status taken after it.
//
// The status held is not always the one the action left. The start runs in
// the loop of the monitor, which reads no status meanwhile, and the end of
// the stop before it may be read before the status that stop posted: the
// start failed, the status held was still the up from before the stop, and
// the instance, down, was counted restarted, the restart ended done with no
// failure left (qatests 301.08.2). The status the failed command posted is
// dated before the monitor changed state, as the one of an unprovision (see
// unprovisionedFromUnprovisionSuccess): the one refreshed decides.
func (t *Manager) restartWaitsStatusOfFailedAction() bool {
	endedAt := t.state.StateUpdatedAt
	if !t.instStatus[t.localhost].UpdatedAt.Before(endedAt) {
		return false
	}
	if !t.restartStatusAskedFor.Equal(endedAt) {
		t.restartStatusAskedFor = endedAt
		t.loggerWithState().Infof("restart: instance is %s, wait for a status taken after it", t.state.State)
		t.requestStatusRefresh(t.instConfig.Priority)
	}
	return true
}

// isLocalRestarted says the local instance is in the state the start of the
// restart is to leave it in.
//
// A forced restart of an instance found stdby up starts its standby resources
// only (see orchestrateRestartedOnShutdown), so stdby up is where its start
// ends when it succeeds, and where a failed one may have ended too. Any other
// restart starts the instance, which stdby up is not.
func (t *Manager) isLocalRestarted() bool {
	if t.isLocalStarted() {
		return true
	}
	return t.restartedOptions().Force && t.restartStandbyOnly && t.instStatus[t.localhost].Avail.Is(status.StandbyUp)
}

func (t *Manager) orchestrateRestartedOnRestarted() {
	for nodename, instanceMonitor := range t.instMonitor {
		if instanceMonitor.OrchestrationIsDone {
			continue
		}
		switch instanceMonitor.State {
		case instance.MonitorStateRestarted:
			continue
		case instance.MonitorStateStartFailure, instance.MonitorStateEvicted:
			continue
		case instance.MonitorStateStopFailure:
			continue
		}
		t.loggerWithState().Infof("instance on %s state is %s -> wait", nodename, instanceMonitor.State)
		return
	}
	t.enableMonitor("all instances are restarted, failed or orchestrate done")
	t.doneAndIdle()
	t.clearPending()
}

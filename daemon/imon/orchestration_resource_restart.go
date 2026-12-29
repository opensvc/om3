package imon

import (
	"fmt"
	"sort"
	"time"

	"github.com/rs/zerolog"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/provisioned"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/core/topology"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/command"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/toc"
)

type (
	todoMap map[string]bool

	// orchestrationResource manages the resource orchestration state, scheduling,
	// and actions for restart/monitoring.
	orchestrationResource struct {
		// scheduler represents a timer used to schedule the restart of the
		// resources of the group: see restartsAsStandby.
		scheduler *time.Timer

		// scheduled tracks the set of resources identified by their IDs that
		// are currently scheduled for a specific action.
		scheduled map[string]bool

		// standby indicates whether the resources of the group are
		// restarted with startstandby, or with start.
		standby bool

		// restartedAt is when the exec of the last restart ended, on the
		// local clock. The resources are not judged again on a local
		// instance status older than that: see waitRestartStatus.
		restartedAt time.Time

		log *plog.Logger
	}
)

const (
	enableMonitorMsg  = "enable resource restart and monitoring"
	disableMonitorMsg = "disable resource restart and monitoring"
)

var (
	resourceOrchestrableKinds = naming.NewKinds(naming.KindSvc, naming.KindVol)
)

// disableMonitor disables the resource restart and monitoring by setting
// the local expectation to "none".
// format is used to log changing reason, format == "" => no logging.
func (t *Manager) disableMonitor(format string, a ...any) bool {
	if format != "" {
		format = format + ": %s"
		a = append(a, disableMonitorMsg)
	}
	return t.setLocalExpect(instance.MonitorLocalExpectNone, format, a...)
}

// enableMonitor resets the monitor action execution time and sets the
// local expected state to "Started" with a message.
// It resets the MonitorActionExecutedAt on each call to always rearm the
// next monitor action.
// format is used to log changing reason, format == "" => no logging.
func (t *Manager) enableMonitor(format string, a ...any) bool {
	if format != "" {
		format = format + ": %s"
		a = append(a, enableMonitorMsg)
	}
	// reset the last monitor action execution time, to rearm the next monitor action
	t.state.MonitorActionExecutedAt = time.Time{}
	return t.setLocalExpect(instance.MonitorLocalExpectStarted, format, a...)
}

// setLocalExpect sets the local expect value for monitoring.
// format is used to log changing reason, format == "" => no logging.
func (t *Manager) setLocalExpect(localExpect instance.MonitorLocalExpect, format string, a ...any) bool {
	if t.state.LocalExpect != localExpect {
		t.change = true
		if format != "" {
			t.loggerWithState().Infof(format, a...)
		}
		t.state.LocalExpect = localExpect
		return true
	} else {
		if format != "" {
			msg := fmt.Sprintf(format, a...)
			t.loggerWithState().Tracef("%s: local expect is already %s", msg, localExpect)
		}
		return false
	}
}

func (t todoMap) Add(rid string) {
	t[rid] = true
}

func (t todoMap) Del(rid string) {
	delete(t, rid)
}

func (t todoMap) IsEmpty() bool {
	return len(t) == 0
}

func newTodoMap() todoMap {
	m := make(todoMap)
	return m
}

func (t *Manager) monitorActionCalled() bool {
	return !t.state.MonitorActionExecutedAt.IsZero()
}

func (t *Manager) doMonitorAction(rid string, action instance.MonitorAction) {
	t.state.MonitorActionExecutedAt = time.Now()
	if !t.isValidMonitorAction(action) {
		return
	}
	if err := t.doPreMonitorAction(); err != nil {
		t.log.Errorf("pre monitor action: %s", err)
	}

	t.log.Infof("do monitor action: %s", action)
	t.pubMonitorAction(rid, action)

	switch action {
	case instance.MonitorActionCrash:
		if err := toc.Crash(); err != nil {
			t.log.Errorf("monitor action %s: %s", action, err)
		}
	case instance.MonitorActionFreezeStop:
		t.doFreezeStop()
		t.doStop()
	case instance.MonitorActionReboot:
		if err := toc.Reboot(); err != nil {
			t.log.Errorf("monitor action %s: %s", action, err)
		}
	case instance.MonitorActionSwitch:
		if reason := t.dataCompatPause(); reason != "" {
			// No peer would take the object over.
			t.log.Warnf("monitor action %s skipped: %s", action, reason)
			return
		}
		t.createPendingWithDuration(stopDuration)
		t.disableMonitor("monitor action switch stopping")
		// The instance stopped is evicted, and not start failed: no
		// start failed, the node is left out of the placement for a
		// resource the monitor found down.
		t.evictReason = t.switchReason(rid)
		t.queueAction(t.crmStop, instance.MonitorStateStopProgress, instance.MonitorStateEvicted, instance.MonitorStateStopFailure)
	}
}

// pauseMonitorSwitch holds the monitor action switch planned for rid while
// the orchestration of the object is paused, and says so: no peer would take
// the object over. The instance is left as it is, not evicted, and the action
// marked as called, so that it is not planned again on every pass. The
// switch is planned again once the pause is over.
func (t *Manager) pauseMonitorSwitch(rid string) bool {
	if t.initialMonitorAction != instance.MonitorActionSwitch {
		return false
	}
	reason := t.dataCompatPause()
	if reason == "" {
		return false
	}
	t.log.Warnf("monitor action %s for resource %s held: %s", t.initialMonitorAction, rid, reason)
	t.monitorSwitchPaused = true
	t.state.MonitorActionExecutedAt = time.Now()
	t.change = true
	return true
}

// resumeMonitorSwitch plans again the monitor action switch held by
// pauseMonitorSwitch once the pause is over: the resource still down calls
// it on this pass.
func (t *Manager) resumeMonitorSwitch() {
	if !t.monitorSwitchPaused || t.dataCompatPause() != "" {
		return
	}
	t.log.Infof("monitor action %s no longer held", t.initialMonitorAction)
	t.monitorSwitchPaused = false
	t.state.MonitorActionExecutedAt = time.Time{}
	t.change = true
}

// switchReason says why the monitor action switch stops the instance: the
// resource rid the monitor found down, and its status.
func (t *Manager) switchReason(rid string) string {
	const s = "stopped by the monitor action switch"
	if rid == "" {
		return s
	}
	if rs, ok := t.instStatus[t.localhost].Resources[rid]; ok {
		return fmt.Sprintf("%s: %s %s", s, rid, rs.Status)
	}
	return fmt.Sprintf("%s: %s", s, rid)
}

// doPreMonitorAction executes a user-defined command before imon runs the
// MonitorAction. This command can detect a situation where the MonitorAction
// can not succeed, and decide to do another action.
func (t *Manager) doPreMonitorAction() error {
	if t.instConfig.PreMonitorAction == "" {
		return nil
	}
	t.log.Infof("execute pre monitor action: %s", t.instConfig.PreMonitorAction)
	cmdArgs, err := command.CmdArgsFromString(t.instConfig.PreMonitorAction)
	if err != nil {
		return err
	}
	if len(cmdArgs) == 0 {
		return nil
	}
	cmd := command.New(
		command.WithName(cmdArgs[0]),
		command.WithVarArgs(cmdArgs[1:]...),
		command.WithLogger(t.log),
		command.WithStdoutLogLevel(zerolog.InfoLevel),
		command.WithStderrLogLevel(zerolog.ErrorLevel),
		command.WithTimeout(60*time.Second),
	)
	return cmd.Run()
}

func (t *Manager) pubMonitorAction(rid string, action instance.MonitorAction) {
	t.publisher.Pub(
		&msgbus.InstanceMonitorAction{
			Path:   t.path,
			Node:   t.localhost,
			Action: action,
			RID:    rid,
		}, t.pubLabels...)
}

// orchestrateResourceRestart manages the restart orchestration process for resources,
// handling delays, timers, and retries.
func (t *Manager) orchestrateResourceRestart() {
	// only available for svc or vol
	if !resourceOrchestrableKinds.Has(t.path.Kind) {
		// discard non svc or vol
		return
	}

	t.resumeMonitorSwitch()

	// ignore during an orchestration tearing the instance down, or
	// freezing it, as v2 did: a restart would race its actions, and the
	// restarts already scheduled are dropped, not to fire in their middle.
	if reason := restartBlockedByGlobalExpect(t.state.GlobalExpect); reason != "" {
		t.cancelResourceOrchestrateSchedules(reason)
		return
	}

	// ignore if the instance status does not exist
	if _, ok := t.instStatus[t.localhost]; !ok {
		t.log.Infof("skip restart: missing instance status")
		t.cancelResourceOrchestrateSchedules("missing instance status")
		return
	}

	// ignore if the node is frozen
	if t.nodeStatus[t.localhost].IsFrozen() {
		t.log.Tracef("skip restart: node is frozen")
		t.cancelResourceOrchestrateSchedules("node is frozen")
		return
	}

	// ignore if the node is not idle
	if t.nodeMonitor[t.localhost].State != node.MonitorStateIdle {
		t.log.Tracef("skip restart: node is %s", t.nodeMonitor[t.localhost].State)
		t.cancelResourceOrchestrateSchedules(fmt.Sprintf("node is %s", t.nodeMonitor[t.localhost].State))
		return
	}

	// ignore an instance down a tombstone blocks: the daemon starts
	// nothing of it on its own, standby resources included. One still up
	// keeps its restarts: a blocked instance is never stopped here.
	if issue, _ := t.tombstoneIssue(); issue != "" && !t.instStatus[t.localhost].Avail.Is(status.Up, status.Warn) {
		t.log.Tracef("skip restart: %s", issue)
		t.cancelResourceOrchestrateSchedules(issue)
		return
	}

	if t.state.LocalExpect == instance.MonitorLocalExpectEvicted && t.state.State == instance.MonitorStateStopFailure {
		if action, ok := t.getValidMonitorAction(1); ok {
			t.disableMonitor("initial monitor action failed, try alternate monitor action %s", action)
			t.doMonitorAction("", action)
		} else {
			t.disableMonitor("initial monitor action failed, no alternate monitor action")
		}
	}

	// ignore if the instance is frozen
	if t.instStatus[t.localhost].IsFrozen() {
		t.log.Tracef("skip restart: instance is frozen")
		t.cancelResourceOrchestrateSchedules("instance is frozen")
		return
	}

	// ignore if the instance is not provisioned
	if instanceStatus := t.instStatus[t.localhost]; instanceStatus.Provisioned.IsOneOf(provisioned.False, provisioned.Mixed, provisioned.Undef) {
		t.log.Tracef("skip restart: provisioned is %s", instanceStatus.Provisioned)
		t.cancelResourceOrchestrateSchedules(fmt.Sprintf("provisioned is %s", instanceStatus.Provisioned))
		return
	}

	// ignore if the instance has no monitor data
	instMonitor, ok := t.GetInstanceMonitor(t.localhost)
	if !ok {
		t.log.Tracef("skip restart: no instance monitor")
		t.cancelResourceOrchestrateSchedules("no instance monitor")
		return
	}

	// ignore if the instance is not idle, start failed or stop failed.
	switch instMonitor.State {
	case instance.MonitorStateIdle, instance.MonitorStateStartFailure, instance.MonitorStateEvicted, instance.MonitorStateStopFailure:
		// pass
	default:
		t.log.Tracef("skip restart: state=%s", instMonitor.State)
		return
	}

	if t.waitRestartStatus() {
		return
	}

	todoRestart := newTodoMap()
	todoStandby := newTodoMap()

	// A failover instance down while a peer runs the object is no longer
	// the one started, whatever stopped it: its resources stopped alone,
	// the object moved. Restarting them, or the monitor action of one,
	// would run the object twice, or act on a node it does not run on.
	if t.state.LocalExpect == instance.MonitorLocalExpectStarted {
		if peer := t.failoverRunsOnPeer(); peer != "" {
			t.disableMonitor("the object runs on %s", peer)
		}
	}

	t.dropRestartsOfOtherLocalExpect()

	started := t.state.LocalExpect == instance.MonitorLocalExpectStarted

	for rid, rstat := range t.instStatus[t.localhost].Resources {
		// Encap node does not manage restart for encap resources.
		// The master node will manage.
		if rstat.IsEncap {
			continue
		}
		rcfg := t.instConfig.Resources.Get(rid)
		if rcfg == nil {
			continue
		}
		rmon := t.state.Resources.Get(rid)
		needRestart, needMonitorAction, err := t.orchestrateResourcePlan("", rid, rcfg, rmon, rstat, started)
		if err != nil {
			t.log.Errorf("orchestrate resource plan for resource %s: %s", rid, err)
			t.cancelResourceOrchestrateSchedules("plan error")
			return
		} else if needMonitorAction && t.pauseMonitorSwitch(rid) {
			t.cancelResourceOrchestrateSchedules("monitor action held")
		} else if needMonitorAction {
			t.setLocalExpect(instance.MonitorLocalExpectEvicted, "monitor action evicting: %s", disableMonitorMsg)
			t.doMonitorAction(rid, t.initialMonitorAction)
			t.cancelResourceOrchestrateSchedules("monitor action called")
		} else if needRestart {
			if restartsAsStandby(rcfg, started) {
				todoStandby.Add(rid)
			} else {
				todoRestart.Add(rid)
			}
		}
	}

	for encapRID, encapStatus := range t.instStatus[t.localhost].Encap {
		if rStatus, ok := t.instStatus[t.localhost].Resources[encapRID]; ok && !rStatus.Status.Is(status.Up, status.Standby) {
			continue
		}
		for rid, rstat := range encapStatus.Resources {
			rcfg := t.instConfig.Resources.Get(rid)
			if rcfg == nil {
				continue
			}
			// TODO: each encap rid should have a private rmon
			rmon := t.state.Resources.Get(rid)
			needRestart, needMonitorAction, err := t.orchestrateResourcePlan(encapRID, rid, rcfg, rmon, rstat, started)
			if err != nil {
				t.log.Errorf("orchestrate resource plan for resource %s: %s", rid, err)
				t.cancelResourceOrchestrateSchedules("plan error")
				return
			} else if needMonitorAction && t.pauseMonitorSwitch(rid) {
				t.cancelResourceOrchestrateSchedules("monitor action held")
			} else if needMonitorAction {
				t.setLocalExpect(instance.MonitorLocalExpectEvicted, "monitor action evicting: %s", disableMonitorMsg)
				t.doMonitorAction(rid, t.initialMonitorAction)
				t.cancelResourceOrchestrateSchedules("monitor action called")
			} else if needRestart {
				if restartsAsStandby(rcfg, started) {
					todoStandby.Add(rid)
				} else {
					todoRestart.Add(rid)
				}
			}
		}
	}

	// Prepare scheduled resource restart
	if len(todoStandby) > 0 {
		t.resourceRestartSchedule(todoStandby, true)
	}
	if len(todoRestart) > 0 {
		t.resourceRestartSchedule(todoRestart, false)
	}
}

// dropScheduledRestarts drops the restarts of or scheduled and not run, and
// gives back the retry their scheduling took: a restart that never ran is no
// attempt, and a resource down after a freeze would otherwise be left with
// fewer restarts, or none.
func (t *Manager) dropScheduledRestarts(or *orchestrationResource, reason string) bool {
	for rid, consumed := range or.scheduled {
		if !consumed {
			continue
		}
		if rmon := t.state.Resources.Get(rid); rmon != nil && rmon.Restart != nil {
			rmon.Restart.Remaining++
			t.state.Resources.Set(rid, *rmon)
		}
	}
	return or.dropAllScheduled(reason)
}

// restartBlockedByGlobalExpect returns why no resource is to restart while
// the global expect is the one of an orchestration tearing the instance down
// or freezing it, and nothing otherwise.
func restartBlockedByGlobalExpect(globalExpect instance.MonitorGlobalExpect) string {
	switch globalExpect {
	case instance.MonitorGlobalExpectPurged,
		instance.MonitorGlobalExpectUnprovisioned,
		instance.MonitorGlobalExpectDeleted,
		instance.MonitorGlobalExpectFrozen:
		return fmt.Sprintf("global expect is %s", globalExpect)
	}
	return ""
}

// resourceRestartSchedule schedules a restart for resources based on the provided resource map and standby mode.
// It updates the state of resources with associated restart timers and logs the operation.
func (t *Manager) resourceRestartSchedule(todo todoMap, standby bool) {
	rids, delay := t.getRidsAndDelay(todo)
	if len(rids) == 0 {
		return
	}

	or := t.orchestrationResource(standby)
	or.log.Infof("schedule restart resources %v in %s", rids, delay)
	or.scheduler = time.AfterFunc(delay, func() {
		t.cmdC <- cmdResourceRestart{
			rids:    rids,
			standby: standby,
		}
	})

	for _, rid := range rids {
		rmon := t.state.Resources.Get(rid)
		if rmon == nil {
			continue
		}
		// The value says the scheduling took a retry, which a drop of
		// the restart before it runs gives back.
		consumed := rmon.Restart != nil && rmon.Restart.Remaining > 0
		rmon.DecRestartRemaining()
		t.state.Resources.Set(rid, *rmon)
		t.change = true
		or.scheduled[rid] = consumed
	}

}

// resourceRestart restarts the specified resources and updates their state in the resource monitor.
// Accepts a list of resource IDs and a boolean indicating if standby mode should be used.
// Queues the appropriate start operation and initiates a state transition.
func (t *Manager) resourceRestart(resourceRids []string, standby bool) {
	now := time.Now()
	rids := make([]string, 0, len(resourceRids))
	or := t.orchestrationResource(standby)

	// The restart was planned earlier: what was true then is checked
	// again. Fired while the monitor runs another action, as the
	// unprovision of a purge, or waits for one, as the children of a stop,
	// the start would replace the state of that action or that wait. It
	// goes on from the states it is planned from, and from the ready of a
	// start the orchestration prepares: the restart starts the resources
	// before that start does.
	reason := restartBlockedByGlobalExpect(t.state.GlobalExpect)
	switch t.state.State {
	case instance.MonitorStateIdle,
		instance.MonitorStateReady,
		instance.MonitorStateStartFailure,
		instance.MonitorStateEvicted,
		instance.MonitorStateStopFailure:
	default:
		reason = fmt.Sprintf("state is %s", t.state.State)
	}
	if reason != "" {
		if t.dropScheduledRestarts(or, reason) {
			t.change = true
		}
		return
	}
	t.dropRestartsOfOtherLocalExpect()
	for _, rid := range resourceRids {
		rmon := t.state.Resources.Get(rid)
		if rmon == nil {
			continue
		}

		if _, ok := or.scheduled[rid]; !ok {
			or.log.Infof("drop restart rid %s: not anymore candidate", rid)
			continue
		}
		rids = append(rids, rid)
		rmon.Restart.LastAt = now
		t.state.Resources.Set(rid, *rmon)
		t.change = true
		delete(or.scheduled, rid)
	}
	if len(rids) == 0 {
		or.log.Infof("abort restart: no more candidates")
		return
	}
	if t.state.State == instance.MonitorStateReady {
		// The start prepared is replaced: its timer goes.
		t.clearPending()
	}
	queueFunc := t.queueResourceStart
	if standby {
		queueFunc = t.queueResourceStartStandby
	}
	action := func() error {
		err := queueFunc(rids)
		or.restartedAt = time.Now()
		return err
	}
	t.doTransitionAction(action, instance.MonitorStateStartProgress, instance.MonitorStateIdle, instance.MonitorStateStartFailure)

	// The status the start posted is dated within the command, before the
	// exec ended, so it can not tell it follows the restart: a status
	// evaluated now does, and is the one the restart is judged on.
	t.requestStatusRefresh(t.instConfig.Priority)
}

// resourceRestartedAt returns when the exec of the last restart ended,
// standby or regular, and the zero time when none ran.
func (t *Manager) resourceRestartedAt() time.Time {
	regular, standby := t.regularResourceOrchestrate.restartedAt, t.standbyResourceOrchestrate.restartedAt
	if regular.After(standby) {
		return regular
	}
	return standby
}

// waitRestartStatus returns true while the local instance status is older
// than the end of the last restart exec, and the resources are not to be
// judged on it.
//
// The imon goroutine is blocked during the exec, and the status the start
// posted is read after the exec ended, maybe after an orchestration pass.
// That pass would judge the resources on the status that triggered the
// restart: a resource up again would be found still down, with no restart
// left, and the monitor action would run though the restart succeeded.
//
// The refresh asked at the end of the restart brings a newer status, whose
// event orchestrates again. Should it not come, as with a status evaluation
// failing, the outdated timer asks another, paced by its floor, and the
// resources are still judged on a status taken after the restart.
func (t *Manager) waitRestartStatus() bool {
	restartedAt := t.resourceRestartedAt()
	if !t.instStatus[t.localhost].UpdatedAt.Before(restartedAt) {
		return false
	}
	t.log.Infof("wait for the status of the restart")
	t.armOutdatedTimer(time.Now())
	return true
}

// getRidsAndDelay processes a todoMap to retrieve resource IDs and calculates the maximum required restart delay.
func (t *Manager) getRidsAndDelay(todo todoMap) ([]string, time.Duration) {
	var maxDelay time.Duration
	rids := make([]string, 0)
	now := time.Now()
	for rid := range todo {
		rcfg := t.instConfig.Resources.Get(rid)
		if rcfg == nil {
			continue
		}
		rmon := t.state.Resources.Get(rid)
		if rmon == nil {
			continue
		}
		if rcfg.RestartDelay != nil {
			notBefore := rmon.Restart.LastAt.Add(*rcfg.RestartDelay)
			if now.Before(notBefore) {
				delay := notBefore.Sub(now)
				if delay > maxDelay {
					maxDelay = delay
				}
			}
		}
		rids = append(rids, rid)
	}
	return rids, maxDelay
}

func (t *Manager) getValidMonitorAction(stage int) (action instance.MonitorAction, ok bool) {
	if stage >= len(t.instConfig.MonitorAction) {
		return
	}
	action = t.instConfig.MonitorAction[stage]
	ok = t.isValidMonitorAction(action)
	return
}

func (t *Manager) isValidMonitorAction(action instance.MonitorAction) bool {
	switch action {
	case instance.MonitorActionCrash,
		instance.MonitorActionFreezeStop,
		instance.MonitorActionNone,
		instance.MonitorActionReboot,
		instance.MonitorActionSwitch:
		return true
	default:
		t.log.Infof("unsupported monitor action: %s", action)
		return false
	}
}

// dropRestartsOfOtherLocalExpect drops the restarts scheduled for a local
// expect the instance no longer has. Still scheduled, the plan would skip
// their resources as such rather than drop them, and their timers would:
//
//   - start the regular resources of an instance stopped meanwhile, or of an
//     object a peer took over,
//
//   - restart apart, by a startstandby, the standby resources the regular
//     ones of an instance started meanwhile need.
//
// The standby resources dropped are planned again on the same pass, for the
// local expect of now, the retry they took given back.
func (t *Manager) dropRestartsOfOtherLocalExpect() {
	or := &t.regularResourceOrchestrate
	switch t.state.LocalExpect {
	case instance.MonitorLocalExpectStarted:
		or = &t.standbyResourceOrchestrate
	case instance.MonitorLocalExpectEvicted:
		// The monitor action of one resource is on its way, or is none:
		// the restarts of the others stay.
		return
	}
	if t.dropScheduledRestarts(or, fmt.Sprintf("local expect is %s", t.state.LocalExpect)) {
		t.change = true
	}
}

// restartsAsStandby says the resource is restarted with startstandby, which
// makes of a standby resource what a node not running the object needs of it.
//
// On an instance started, the start of the instance did more, as the promotion
// of a drbd, and the regular resources need it: a standby resource is
// restarted there as they are, by the same start, as v2 did. Two commands
// would run in no sure order, a regular resource using its retries on a
// standby one still down.
func restartsAsStandby(rcfg *instance.ResourceConfig, started bool) bool {
	return rcfg.IsStandby && !started
}

// isRestartScheduled says a restart of the resource is scheduled, in one group
// or the other: the instance may have started, or stopped being so, since.
func (t *Manager) isRestartScheduled(rid string) bool {
	return t.regularResourceOrchestrate.alreadyScheduled(rid) || t.standbyResourceOrchestrate.alreadyScheduled(rid)
}

// orchestrationResource selects and returns the appropriate orchestration resource
// based on the standby mode flag provided.
func (t *Manager) orchestrationResource(standby bool) *orchestrationResource {
	if standby {
		return &t.standbyResourceOrchestrate
	} else {
		return &t.regularResourceOrchestrate
	}
}

// cancelResourceOrchestrateSchedules drops the restarts scheduled, with their
// timers. Kept scheduled with no timer, a resource would be skipped as such
// by the next plans, and restarted no more.
func (t *Manager) cancelResourceOrchestrateSchedules(reason string) {
	if t.dropScheduledRestarts(&t.standbyResourceOrchestrate, reason) {
		t.change = true
	}
	if t.dropScheduledRestarts(&t.regularResourceOrchestrate, reason) {
		t.change = true
	}
}

// orchestrateResourcePlan determines the plan for resource from its configuration and state.
// It returns flags indicating if a restart, or a monitor action is needed.
// the monitor action is needed when all the following conditions are met:
//
//	    the resource status is not in [NotApplicable, Undef, Up], nor Standby
//	    where that is its place: see isPassiveInPlace
//	    the started is true or the resource configuration is standby
//	    the remaining restarts is 0
//		the `monitor` value is true
//		the `monitor_action` is not `MonitorActionNone`
//
// encapRID is the container the resource is in, and "" for one of the node.
func (t *Manager) orchestrateResourcePlan(encapRID, rid string, rcfg *instance.ResourceConfig, rmon *instance.ResourceMonitor, rStatus resource.Status, started bool) (needRestart, needMonitorAction bool, err error) {
	if rcfg == nil {
		err = fmt.Errorf("orchestrate resource plan called with nil resource monitor")
		return
	}

	or := t.orchestrationResource(restartsAsStandby(rcfg, started))

	dropScheduled := func(rid string, reason string) {
		if t.regularResourceOrchestrate.dropScheduled(rid, reason) {
			t.change = true
		}
		if t.standbyResourceOrchestrate.dropScheduled(rid, reason) {
			t.change = true
		}
	}

	resetRemaining := func(rid string, reason string) {
		if rmon == nil || rmon.Restart == nil {
			return
		}
		if rmon.Restart.Remaining != rcfg.Restart {
			or.log.Infof("rid %s %s: reset restart count to config value (%d -> %d)", rid, reason, rmon.Restart.Remaining, rcfg.Restart)
			rmon.Restart.Remaining = rcfg.Restart
			// reset the last monitor action execution time, to rearm the next monitor action
			t.state.MonitorActionExecutedAt = time.Time{}
			t.state.Resources.Set(rid, *rmon)
			t.change = true
		}
	}

	// dropUnrun drops a restart planned that never ran, and gives back the
	// retry its planning took: the value of scheduled says it took one.
	dropUnrun := func(rid string, reason string) {
		consumed := t.regularResourceOrchestrate.scheduled[rid] || t.standbyResourceOrchestrate.scheduled[rid]
		dropScheduled(rid, reason)
		if consumed && rmon != nil && rmon.Restart != nil {
			rmon.Restart.Remaining++
			t.state.Resources.Set(rid, *rmon)
			t.change = true
		}
	}

	switch {
	case rcfg.IsDisabled:
		reason := "is disabled"
		or.log.Tracef("planFor rid %s skipped: %s", rid, reason)
		dropScheduled(rid, reason)
		resetRemaining(rid, reason)
	case rStatus.Status == status.Undef:
		// The status of the resource is not known, as when the status
		// evaluation reached its deadline before it read the resource.
		// The daemon does not restart the resource, and only cancels a
		// restart already planned. It does not reset the restart count:
		// a reset would give back the restarts used, and arm the monitor
		// action again, for a resource whose status is not read. This
		// case comes before the stopped and not provisioned cases,
		// which reset the restart count, so that an undef resource
		// flagged stopped or not provisioned keeps its count too.
		reason := "status is undef"
		or.log.Tracef("planFor rid %s skipped: %s", rid, reason)
		dropUnrun(rid, reason)
	case rStatus.IsStopped:
		reason := fmt.Sprintf("resource is explicitely stopped")
		or.log.Tracef("planFor rid %s skipped: %s", rid, reason)
		dropScheduled(rid, reason)
		resetRemaining(rid, reason)
	case rStatus.IsProvisioned.State == provisioned.False:
		// As v2 did: the instance read provisioned, a resource of it
		// may not be, as one a provision rolled back, which a start
		// would not find. Its provision makes it.
		reason := "is not provisioned"
		or.log.Tracef("planFor rid %s skipped: %s", rid, reason)
		dropScheduled(rid, reason)
		resetRemaining(rid, reason)
	case rStatus.Status.Is(status.NotApplicable, status.Up), t.isPassiveInPlace(encapRID, rid, rStatus.Status, started):
		reason := fmt.Sprintf("status is %s", rStatus.Status)
		or.log.Tracef("planFor rid %s skipped: %s", rid, reason)
		dropScheduled(rid, reason)
		resetRemaining(rid, reason)
	case rStatus.Status == status.Standby && t.dataCompatPause() != "":
		// Its start would take the active role, which a peer whose data
		// is ignored may have since. The restarts of the other resources
		// need nothing of the peers, and go on. The promotion is planned
		// again once the pause is over, with the restarts it had left.
		reason := t.dataCompatPause()
		or.log.Tracef("planFor rid %s skipped: %s", rid, reason)
		dropUnrun(rid, reason)
	case t.isRestartScheduled(rid):
		or.log.Tracef("planFor rid %s skipped: already scheduled", rid)
	case t.monitorActionCalled():
		or.log.Tracef("planFor rid %s skipped: monitor action has been already called", rid)
	case rcfg.IsStandby || started:
		if rmon == nil || rmon.Restart == nil {
			if rcfg.IsMonitored {
				or.log.Infof("rid %s status %s, no restart configured: need monitor action", rid, rStatus.Status)
				needMonitorAction = true
			}
		} else if rmon.Restart.Remaining == 0 && rcfg.IsMonitored {
			or.log.Infof("rid %s status %s, restart remaining %d out of %d: need monitor action", rid, rStatus.Status, rmon.Restart.Remaining, rcfg.Restart)
			needMonitorAction = true
		} else if rmon.Restart.Remaining > 0 {
			or.log.Infof("rid %s status %s, restart remaining %d out of %d", rid, rStatus.Status, rmon.Restart.Remaining, rcfg.Restart)
			needRestart = true
		}
	default:
		dropScheduled(rid, "not standby or instance is not started")
	}
	return
}

// isPassiveInPlace says the resource is in a passive role, as a secondary drbd,
// and is to stay so.
//
// It is, on an instance not started, and on one with nothing running but its
// standby resources: the action of an object stops its volumes too, whose
// monitor still expects them started the time to see them down.
//
// On an instance started and running, a start gives it the active role back,
// unless a peer has it: the start would be refused, or take it from the peer.
// The live move of a guest leaves its volumes so for a while: the drbd is active
// on the destination, and passive on the source, the volume of the source not
// stopped yet.
//
// The peers are asked for the resource of the same container, encapRID, when it
// is in one: a resource of the node may have the same rid.
func (t *Manager) isPassiveInPlace(encapRID, rid string, s status.T, started bool) bool {
	if s != status.Standby {
		return false
	}
	if !started || !t.instStatus[t.localhost].IsRunning() {
		return true
	}
	for node, instStatus := range t.instStatus {
		if node == t.localhost {
			continue
		}
		resources := instStatus.Resources
		if encapRID != "" {
			resources = instStatus.Encap[encapRID].Resources
		}
		if rstat, ok := resources[rid]; ok && rstat.Status == status.Up {
			return true
		}
	}
	return false
}

// cancelSchedule stops and clears any active scheduler associated with the
// orchestration resource. Logs the cancellation action.
func (or *orchestrationResource) cancelSchedule() {
	if or.scheduler != nil {
		or.log.Infof("cancel previously scheduled restart")
		or.scheduler.Stop()
		or.scheduler = nil
	}
}

// dropScheduled removes a resource from the scheduled list using its ID and
// logs the action with the given reason.
// If the scheduled list becomes empty, it cancels any pending schedule.
// Returns true if the resource was found and removed, otherwise returns false.
func (or *orchestrationResource) dropScheduled(rid string, reason string) (change bool) {
	if _, ok := or.scheduled[rid]; ok {
		delete(or.scheduled, rid)
		change = true
		or.log.Infof("rid %s %s: drop delayed restart", rid, reason)
		if len(or.scheduled) == 0 {
			or.cancelSchedule()
		}
	}
	return
}

// dropAllScheduled cancels the pending schedule and empties the scheduled
// list, logging the resources dropped with the given reason. It returns true
// if a resource was dropped.
func (or *orchestrationResource) dropAllScheduled(reason string) (change bool) {
	or.cancelSchedule()
	if len(or.scheduled) == 0 {
		return false
	}
	rids := make([]string, 0, len(or.scheduled))
	for rid := range or.scheduled {
		rids = append(rids, rid)
	}
	sort.Strings(rids)
	or.log.Infof("%s: drop delayed restart of %v", reason, rids)
	or.scheduled = make(map[string]bool)
	return true
}

// alreadyScheduled returns true if a resource, identified by its ID, has been
// scheduled for a restart (is already in the scheduled map).
func (or *orchestrationResource) alreadyScheduled(rid string) bool {
	_, ok := or.scheduled[rid]
	return ok
}

// failoverRunsOnPeer returns the peer whose instance runs the failover object
// while the local instance is not up, and "" otherwise.
func (t *Manager) failoverRunsOnPeer() string {
	if t.objStatus.Topology != topology.Failover {
		return ""
	}
	if t.instStatus[t.localhost].Avail.Is(status.Up) {
		return ""
	}
	for node, instStatus := range t.instStatus {
		if node != t.localhost && instStatus.Avail.Is(status.Up) {
			return node
		}
	}
	return ""
}

package imon

import (
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/provisioned"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/core/topology"
)

// newRestartTestManager returns the manager of a local instance wanted
// started, its avail local, and the instance of node2 avail peer.
func newRestartTestManager(local, peer status.T) *Manager {
	m := newTestManager(&pubSpy{})
	m.state.LocalExpect = instance.MonitorLocalExpectStarted
	m.nodeMonitor = map[string]node.Monitor{"node1": {State: node.MonitorStateIdle}}
	m.nodeStatus = map[string]node.Status{"node1": {}}
	m.instStatus["node1"] = instance.Status{Avail: local, Provisioned: provisioned.True, UpdatedAt: time.Now()}
	m.instStatus["node2"] = instance.Status{Avail: peer, Provisioned: provisioned.True, UpdatedAt: time.Now()}
	m.outdatedTimer = stoppedTimer()
	return m
}

// newRestartedTestManager returns the manager of a local instance whose
// monitored resource ip#0 was restarted, its last restart used, the exec
// ending at the returned time. The local instance status kept is the one
// that triggered the restart: ip#0 down, dated before the exec ended.
func newRestartedTestManager() (*Manager, time.Time) {
	m := newRestartTestManager(status.Down, status.Down)
	m.regularResourceOrchestrate.log = m.log
	m.standbyResourceOrchestrate.log = m.log
	m.regularResourceOrchestrate.scheduled = make(map[string]bool)
	m.standbyResourceOrchestrate.scheduled = make(map[string]bool)
	m.instConfig.ActorConfig = &instance.ActorConfig{
		Resources: instance.ResourceConfigs{"ip#0": {IsMonitored: true, Restart: 1}},
	}
	m.initialMonitorAction = instance.MonitorActionNone
	m.state.Resources = instance.ResourceMonitors{}
	m.state.Resources.Set("ip#0", instance.ResourceMonitor{Restart: &instance.ResourceMonitorRestart{Remaining: 0}})
	restartedAt := time.Now()
	m.regularResourceOrchestrate.restartedAt = restartedAt
	m.instStatus["node1"] = localStatusWithIP0(status.Down, restartedAt.Add(-3*time.Second))
	return m, restartedAt
}

// localStatusWithIP0 returns a local instance status of ip#0 st, dated at.
func localStatusWithIP0(st status.T, at time.Time) instance.Status {
	return instance.Status{
		Avail:       st,
		Provisioned: provisioned.True,
		UpdatedAt:   at,
		Resources:   instance.ResourceStatuses{"ip#0": resource.Status{Status: st}},
	}
}

// A restart is not judged on the status that triggered it. The status the
// start posts is read after the exec ended, maybe after an orchestration
// pass: that pass waits, the status it holds says ip#0 down with no restart
// left, and the monitor action would run though the restart succeeded.
func TestARestartIsNotJudgedOnTheStatusBeforeIt(t *testing.T) {
	m, _ := newRestartedTestManager()
	m.orchestrateResourceRestart()
	assert.True(t, m.state.MonitorActionExecutedAt.IsZero(), "no monitor action")
	assert.Equal(t, instance.MonitorLocalExpectStarted, m.state.LocalExpect)
	assert.Equal(t, 0, m.state.Resources.Get("ip#0").Restart.Remaining, "the retry budget is untouched")
	assert.True(t, m.outdatedTimer.Stop(), "the outdated timer is armed to refresh the status, should none come")
}

// The status taken after the restart is the one judged: ip#0 up again, no
// monitor action runs, and its restarts are given back as before.
func TestARestartIsJudgedUpOnTheStatusAfterIt(t *testing.T) {
	m, restartedAt := newRestartedTestManager()
	m.orchestrateResourceRestart()
	m.instStatus["node1"] = localStatusWithIP0(status.Up, restartedAt.Add(time.Millisecond))
	m.orchestrateResourceRestart()
	assert.True(t, m.state.MonitorActionExecutedAt.IsZero(), "no monitor action")
	assert.Equal(t, instance.MonitorLocalExpectStarted, m.state.LocalExpect)
	assert.Equal(t, 1, m.state.Resources.Get("ip#0").Restart.Remaining, "the restart count is reset to the config value")
}

// The status taken after the restart says ip#0 still down, with no restart
// left: the monitor action runs, as it did.
func TestARestartIsJudgedDownOnTheStatusAfterIt(t *testing.T) {
	m, restartedAt := newRestartedTestManager()
	m.orchestrateResourceRestart()
	m.instStatus["node1"] = localStatusWithIP0(status.Down, restartedAt.Add(time.Millisecond))
	m.orchestrateResourceRestart()
	assert.False(t, m.state.MonitorActionExecutedAt.IsZero(), "the monitor action runs")
	assert.Equal(t, instance.MonitorLocalExpectEvicted, m.state.LocalExpect)
}

// A standby restart holds the judgment of the resources the same way.
func TestAStandbyRestartIsNotJudgedOnTheStatusBeforeIt(t *testing.T) {
	m, restartedAt := newRestartedTestManager()
	m.regularResourceOrchestrate.restartedAt = time.Time{}
	m.standbyResourceOrchestrate.restartedAt = restartedAt
	m.orchestrateResourceRestart()
	assert.True(t, m.state.MonitorActionExecutedAt.IsZero(), "no monitor action")
}

// A failover instance down while a peer runs the object is no longer the one
// started: restarting its resources would run the object twice.
func TestAFailoverInstanceDownIsNotRestartedWhileAPeerRunsTheObject(t *testing.T) {
	m := newRestartTestManager(status.Down, status.Up)
	m.orchestrateResourceRestart()
	assert.Equal(t, instance.MonitorLocalExpectNone, m.state.LocalExpect)
}

// A regular restart armed before a peer took the object over is dropped with
// its timer: kept, the plan would skip it as already scheduled, and the timer
// would start the resources on this node too. A standby restart stays, as the
// standby resources run on every node.
func TestARestartArmedBeforeAPeerTookTheObjectIsDropped(t *testing.T) {
	m := newRestartTestManager(status.Down, status.Up)
	m.regularResourceOrchestrate.log = m.log
	m.standbyResourceOrchestrate.log = m.log
	fired := make(chan struct{}, 2)
	m.regularResourceOrchestrate.scheduled = map[string]bool{"app#1": true}
	m.regularResourceOrchestrate.scheduler = time.AfterFunc(50*time.Millisecond, func() { fired <- struct{}{} })
	m.standbyResourceOrchestrate.scheduled = map[string]bool{"disk#1": true}
	m.orchestrateResourceRestart()
	assert.Equal(t, instance.MonitorLocalExpectNone, m.state.LocalExpect)
	assert.Empty(t, m.regularResourceOrchestrate.scheduled, "the regular restart is dropped")
	assert.Nil(t, m.regularResourceOrchestrate.scheduler, "its timer is cancelled")
	assert.Equal(t, map[string]bool{"disk#1": true}, m.standbyResourceOrchestrate.scheduled, "the standby restart stays")
	select {
	case <-fired:
		t.Fatal("the timer of the dropped restart fired")
	case <-time.After(150 * time.Millisecond):
	}
}

// The instance running the object, or the one of an object down everywhere,
// stays the one started.
func TestAFailoverInstanceStaysStartedWhenNoPeerRunsTheObject(t *testing.T) {
	for _, c := range []struct{ local, peer status.T }{
		{status.Up, status.Down},
		{status.Down, status.Down},
		{status.Warn, status.Down},
	} {
		m := newRestartTestManager(c.local, c.peer)
		m.orchestrateResourceRestart()
		assert.Equalf(t, instance.MonitorLocalExpectStarted, m.state.LocalExpect, "local %s, peer %s", c.local, c.peer)
	}
}

// A flex object runs on several nodes: a peer up says nothing of this one.
func TestAFlexInstanceStaysStartedWhileAPeerRuns(t *testing.T) {
	m := newRestartTestManager(status.Down, status.Up)
	m.objStatus.Topology = topology.Flex
	m.orchestrateResourceRestart()
	assert.Equal(t, instance.MonitorLocalExpectStarted, m.state.LocalExpect)
}

// A resource stopped on purpose keeps the daemon from starting its instance
// on its own, as the instance flag does: the start would start the resource
// back. A peer takes the object over, and a start a user asks for still
// counts the instance.
func TestAnInstanceWithAResourceStoppedIsNoCandidateOfTheDaemon(t *testing.T) {
	m := newAffinityTestManager(instance.ActorConfig{})
	local := m.instStatus["node1"]
	local.Resources = instance.ResourceStatuses{"app#1": resource.Status{IsStopped: true}, "fs#1": resource.Status{}}
	m.instStatus["node1"] = local
	assert.False(t, m.isStartCandidateLeader(true), "node1 is no candidate of the daemon")
	assert.True(t, m.isStartCandidateLeader(false), "node1 is a candidate of a user start")
	assert.Equal(t, []string{"app#1"}, local.StoppedResources())
}

// A giveback is a user request: the instance to start is the leader of the
// placement, still flagged stopped or frozen, where the ha leader rule
// skipped it and handed the start to a peer that had lowered its own flag
// first, or that a user had unstopped.
func TestGivebackStartsTheLeaderStillFlaggedStopped(t *testing.T) {
	m := newAffinityTestManager(instance.ActorConfig{})
	local := m.instStatus["node1"]
	local.StoppedAt = time.Now()
	m.instStatus["node1"] = local
	assert.False(t, m.isStartCandidateLeader(true), "the daemon, by itself, skips node1")
	assert.True(t, m.isStartCandidateLeader(false), "a request starts it")

	local.StoppedAt = time.Time{}
	local.FrozenAt = time.Now()
	m.instStatus["node1"] = local
	assert.True(t, m.isStartCandidateLeader(false), "frozen, it takes part in a request too")
}

// No resource restarts while the instance is torn down or frozen, as v2: a
// restart scheduled before, as the one of the standby resources of a booting
// node, is dropped with its timer, not to start the resources in the middle
// of the unprovision.
func TestNoRestartWhileTheInstanceIsTornDown(t *testing.T) {
	for _, globalExpect := range []instance.MonitorGlobalExpect{
		instance.MonitorGlobalExpectPurged,
		instance.MonitorGlobalExpectUnprovisioned,
		instance.MonitorGlobalExpectDeleted,
		instance.MonitorGlobalExpectFrozen,
	} {
		m := newRestartTestManager(status.StandbyDown, status.Down)
		m.state.GlobalExpect = globalExpect
		m.standbyResourceOrchestrate.log = m.log
		m.regularResourceOrchestrate.log = m.log
		fired := make(chan struct{}, 1)
		m.standbyResourceOrchestrate.scheduled = map[string]bool{"disk#3": true}
		m.standbyResourceOrchestrate.scheduler = time.AfterFunc(50*time.Millisecond, func() { fired <- struct{}{} })
		m.orchestrateResourceRestart()
		assert.Empty(t, m.standbyResourceOrchestrate.scheduled, globalExpect)
		assert.Nil(t, m.standbyResourceOrchestrate.scheduler, globalExpect)
		select {
		case <-fired:
			t.Fatalf("%s: the timer of the dropped restart fired", globalExpect)
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// A restart whose timer fires while the monitor runs another action, as the
// unprovision of a purge, is dropped: its start would replace the state of
// that action, whose end would be lost.
func TestARestartFiringDuringAnotherActionIsDropped(t *testing.T) {
	m := newRestartTestManager(status.StandbyDown, status.Down)
	m.standbyResourceOrchestrate.log = m.log
	for _, state := range []instance.MonitorState{instance.MonitorStateUnprovisionProgress, instance.MonitorStateWaitChildren} {
		m.state.State = state
		m.standbyResourceOrchestrate.scheduled = map[string]bool{"disk#3": true}
		m.resourceRestart([]string{"disk#3"}, true)
		assert.Equal(t, state, m.state.State, "the action or the wait goes on")
		assert.Empty(t, m.standbyResourceOrchestrate.scheduled, state)
	}
}

// A restart dropped before it ran gives back the retry its scheduling took:
// a resource down after a freeze keeps the restarts it had.
func TestADroppedRestartGivesBackItsRetry(t *testing.T) {
	m := newRestartTestManager(status.StandbyDown, status.Down)
	m.standbyResourceOrchestrate.log = m.log
	m.regularResourceOrchestrate.log = m.log
	m.state.Resources = instance.ResourceMonitors{}
	m.state.Resources.Set("disk#3", instance.ResourceMonitor{Restart: &instance.ResourceMonitorRestart{Remaining: 1}})
	m.standbyResourceOrchestrate.scheduled = map[string]bool{"disk#3": true}

	m.state.GlobalExpect = instance.MonitorGlobalExpectFrozen
	m.orchestrateResourceRestart()
	assert.Empty(t, m.standbyResourceOrchestrate.scheduled)
	assert.Equal(t, 2, m.state.Resources.Get("disk#3").Restart.Remaining, "the retry taken by the scheduling is given back")

	// A scheduling that took no retry, none being left, gives none back.
	m.state.Resources.Set("disk#3", instance.ResourceMonitor{Restart: &instance.ResourceMonitorRestart{Remaining: 0}})
	m.standbyResourceOrchestrate.scheduled = map[string]bool{"disk#3": false}
	m.orchestrateResourceRestart()
	assert.Equal(t, 0, m.state.Resources.Get("disk#3").Restart.Remaining)
}

// The daemon restarts no resource of a blocked instance down, standby ones
// included: a restart armed is cancelled, as on a node frozen. A blocked
// instance still up keeps its restarts.
func TestNoRestartOfABlockedInstanceDown(t *testing.T) {
	arm := func(local status.T, localExpect instance.MonitorLocalExpect, standby bool) (*Manager, chan struct{}) {
		m := newRestartTestManager(local, status.Down)
		m.state.LocalExpect = localExpect
		m.regularResourceOrchestrate.log = m.log
		m.standbyResourceOrchestrate.log = m.log
		m.regularResourceOrchestrate.scheduled = map[string]bool{}
		m.standbyResourceOrchestrate.scheduled = map[string]bool{}
		fired := make(chan struct{}, 1)
		or := m.orchestrationResource(standby)
		or.scheduled = map[string]bool{"disk#1": true}
		or.scheduler = time.AfterFunc(50*time.Millisecond, func() { fired <- struct{}{} })
		setKillers(m, false)
		return m, fired
	}
	m, fired := arm(status.Down, instance.MonitorLocalExpectNone, true)
	m.orchestrateResourceRestart()
	assert.Nil(t, m.standbyResourceOrchestrate.scheduler, "blocked and down: the standby restart is cancelled")
	select {
	case <-fired:
		t.Fatal("the restart of a blocked instance down fired")
	case <-time.After(150 * time.Millisecond):
	}

	m, _ = arm(status.Warn, instance.MonitorLocalExpectStarted, false)
	m.orchestrateResourceRestart()
	assert.NotNil(t, m.regularResourceOrchestrate.scheduler, "blocked and up: its restarts stay")
	m.regularResourceOrchestrate.cancelSchedule()
}

// A resource whose own provisioned state is false, as one a provision rolled
// back, is not restarted, the instance read provisioned: a start would not
// find what it names. Its provision makes it.
func TestAResourceNotProvisionedIsNotRestarted(t *testing.T) {
	m := newRestartTestManager(status.Down, status.Down)
	m.regularResourceOrchestrate.log = m.log
	m.standbyResourceOrchestrate.log = m.log
	m.regularResourceOrchestrate.scheduled = make(map[string]bool)
	m.standbyResourceOrchestrate.scheduled = make(map[string]bool)
	rcfg := &instance.ResourceConfig{IsMonitored: true, IsStandby: true, Restart: 2}
	rmon := &instance.ResourceMonitor{Restart: &instance.ResourceMonitorRestart{Remaining: 2}}
	down := resource.Status{Status: status.StandbyDown, IsProvisioned: resource.ProvisionStatus{State: provisioned.False}}
	needRestart, needMonitorAction, err := m.orchestrateResourcePlan("disk#1", rcfg, rmon, down, false)
	assert.NoError(t, err)
	assert.False(t, needRestart)
	assert.False(t, needMonitorAction)

	down.IsProvisioned.State = provisioned.True
	needRestart, _, err = m.orchestrateResourcePlan("disk#1", rcfg, rmon, down, false)
	assert.NoError(t, err)
	assert.True(t, needRestart, "provisioned")
}

// newStandbyRestartTestManager returns the manager of a local instance wanted
// started or not, its standby disk#1 and its regular app#1 down, both to
// restart.
func newStandbyRestartTestManager(peer status.T, localExpect instance.MonitorLocalExpect) *Manager {
	m := newRestartTestManager(status.Down, peer)
	m.cmdC = make(chan any, 2)
	m.state.LocalExpect = localExpect
	m.regularResourceOrchestrate.log = m.log
	m.standbyResourceOrchestrate.log = m.log
	m.regularResourceOrchestrate.scheduled = make(map[string]bool)
	m.standbyResourceOrchestrate.scheduled = make(map[string]bool)
	m.instConfig.ActorConfig = &instance.ActorConfig{
		Resources: instance.ResourceConfigs{
			"disk#1": {IsStandby: true, Restart: 2},
			"app#1":  {Restart: 1},
		},
	}
	m.state.Resources = instance.ResourceMonitors{}
	m.state.Resources.Set("disk#1", instance.ResourceMonitor{Restart: &instance.ResourceMonitorRestart{Remaining: 2}})
	m.state.Resources.Set("app#1", instance.ResourceMonitor{Restart: &instance.ResourceMonitorRestart{Remaining: 1}})
	local := m.instStatus["node1"]
	local.Resources = instance.ResourceStatuses{
		"disk#1": resource.Status{Status: status.StandbyDown, IsStandby: true},
		"app#1":  resource.Status{Status: status.Down},
	}
	m.instStatus["node1"] = local
	return m
}

// restartCommands returns the restarts the timers asked for.
func restartCommands(m *Manager) (l []cmdResourceRestart) {
	for {
		select {
		case i := <-m.cmdC:
			c := i.(cmdResourceRestart)
			sort.Strings(c.rids)
			l = append(l, c)
		case <-time.After(100 * time.Millisecond):
			return l
		}
	}
}

// On an instance started, one start restarts the standby resources with the
// regular ones, which may need them: apart, the regular restart could run
// first, and use its retries on a standby resource still down.
func TestAStandbyResourceOfAStartedInstanceIsRestartedWithTheOthers(t *testing.T) {
	m := newStandbyRestartTestManager(status.Down, instance.MonitorLocalExpectStarted)
	m.orchestrateResourceRestart()
	assert.Equal(t, []cmdResourceRestart{{rids: []string{"app#1", "disk#1"}, standby: false}}, restartCommands(m))

	// Scheduled in the regular group, it is not planned again.
	m.orchestrateResourceRestart()
	assert.Empty(t, restartCommands(m))
	assert.Equal(t, 1, m.state.Resources.Get("disk#1").Restart.Remaining)
}

// On an instance not started, only the standby resources are restarted, as
// standby.
func TestAStandbyResourceOfAnInstanceNotStartedIsRestartedAsStandby(t *testing.T) {
	m := newStandbyRestartTestManager(status.Down, instance.MonitorLocalExpectNone)
	m.orchestrateResourceRestart()
	assert.Equal(t, []cmdResourceRestart{{rids: []string{"disk#1"}, standby: true}}, restartCommands(m))
}

// The standby resource of a restart dropped because a peer took the object
// over is planned again as standby, the dropped restart using no retry.
func TestTheStandbyResourceOfADroppedRestartIsRestartedAsStandby(t *testing.T) {
	m := newStandbyRestartTestManager(status.Up, instance.MonitorLocalExpectStarted)
	m.regularResourceOrchestrate.scheduled = map[string]bool{"app#1": true, "disk#1": true}
	m.state.Resources.Get("disk#1").Restart.Remaining = 1
	m.state.Resources.Get("app#1").Restart.Remaining = 0
	m.orchestrateResourceRestart()
	assert.Equal(t, instance.MonitorLocalExpectNone, m.state.LocalExpect)
	assert.Empty(t, m.regularResourceOrchestrate.scheduled)
	assert.Equal(t, []cmdResourceRestart{{rids: []string{"disk#1"}, standby: true}}, restartCommands(m))
	assert.Equal(t, 1, m.state.Resources.Get("disk#1").Restart.Remaining, "one retry taken out of two")
	assert.Equal(t, 1, m.state.Resources.Get("app#1").Restart.Remaining, "the retry is given back")
}

// A standby restart scheduled before the instance started is planned again
// with the regular ones, its timer stopped: apart, it could run after them.
func TestAStandbyRestartScheduledBeforeTheStartJoinsTheOthers(t *testing.T) {
	m := newStandbyRestartTestManager(status.Down, instance.MonitorLocalExpectStarted)
	fired := make(chan struct{}, 1)
	m.standbyResourceOrchestrate.scheduled = map[string]bool{"disk#1": true}
	m.standbyResourceOrchestrate.scheduler = time.AfterFunc(50*time.Millisecond, func() { fired <- struct{}{} })
	m.state.Resources.Set("disk#1", instance.ResourceMonitor{Restart: &instance.ResourceMonitorRestart{Remaining: 1}})
	m.orchestrateResourceRestart()
	assert.Equal(t, []cmdResourceRestart{{rids: []string{"app#1", "disk#1"}, standby: false}}, restartCommands(m))
	assert.Empty(t, fired, "the timer is stopped")
	assert.Empty(t, m.standbyResourceOrchestrate.scheduled)
	assert.Equal(t, 1, m.state.Resources.Get("disk#1").Restart.Remaining, "one retry taken out of two")
}

// The restarts waiting for their delay when the instance is stopped do not
// start it back: the regular ones are dropped, the standby ones planned again
// as standby.
func TestARestartScheduledBeforeTheStopIsDropped(t *testing.T) {
	m := newStandbyRestartTestManager(status.Down, instance.MonitorLocalExpectStarted)
	fired := make(chan struct{}, 1)
	m.regularResourceOrchestrate.scheduled = map[string]bool{"app#1": true, "disk#1": true}
	m.regularResourceOrchestrate.scheduler = time.AfterFunc(50*time.Millisecond, func() { fired <- struct{}{} })
	m.state.Resources.Set("disk#1", instance.ResourceMonitor{Restart: &instance.ResourceMonitorRestart{Remaining: 1}})
	m.state.Resources.Set("app#1", instance.ResourceMonitor{Restart: &instance.ResourceMonitorRestart{Remaining: 0}})
	m.disableMonitor("orchestrate stop")
	m.orchestrateResourceRestart()
	assert.Equal(t, []cmdResourceRestart{{rids: []string{"disk#1"}, standby: true}}, restartCommands(m))
	assert.Empty(t, fired, "the timer is stopped")
	assert.Empty(t, m.regularResourceOrchestrate.scheduled)
	assert.Equal(t, 1, m.state.Resources.Get("app#1").Restart.Remaining, "the retry is given back")
}

// A restart whose timer ends once the instance is stopped, before the pass
// dropping it, starts nothing.
func TestARestartFiringOnceTheInstanceIsStoppedIsDropped(t *testing.T) {
	m := newStandbyRestartTestManager(status.Down, instance.MonitorLocalExpectNone)
	m.state.State = instance.MonitorStateIdle
	m.regularResourceOrchestrate.scheduled = map[string]bool{"app#1": true}
	m.state.Resources.Set("app#1", instance.ResourceMonitor{Restart: &instance.ResourceMonitorRestart{Remaining: 0}})
	m.resourceRestart([]string{"app#1"}, false)
	assert.Equal(t, instance.MonitorStateIdle, m.state.State, "no start")
	assert.True(t, m.regularResourceOrchestrate.restartedAt.IsZero())
	assert.Equal(t, 1, m.state.Resources.Get("app#1").Restart.Remaining, "the retry is given back")
}

// A freeze stops the timers of the restarts. The resources are planned again
// once unfrozen, with the retry the restarts dropped had taken: kept as
// scheduled with no timer, they were skipped until seen up.
func TestARestartDroppedByAFreezeIsPlannedAgain(t *testing.T) {
	freeze := map[string]func(m *Manager, at time.Time){
		"instance": func(m *Manager, at time.Time) {
			local := m.instStatus["node1"]
			local.FrozenAt = at
			m.instStatus["node1"] = local
		},
		"node": func(m *Manager, at time.Time) {
			m.nodeStatus["node1"] = node.Status{FrozenAt: at}
		},
	}
	for name, setFrozenAt := range freeze {
		t.Run(name, func(t *testing.T) {
			m := newStandbyRestartTestManager(status.Down, instance.MonitorLocalExpectStarted)
			fired := make(chan struct{}, 1)
			m.regularResourceOrchestrate.scheduled = map[string]bool{"app#1": true}
			m.regularResourceOrchestrate.scheduler = time.AfterFunc(50*time.Millisecond, func() { fired <- struct{}{} })
			m.state.Resources.Set("app#1", instance.ResourceMonitor{Restart: &instance.ResourceMonitorRestart{Remaining: 0}})

			setFrozenAt(m, time.Now())
			m.orchestrateResourceRestart()
			assert.Empty(t, m.regularResourceOrchestrate.scheduled)
			assert.Equal(t, 1, m.state.Resources.Get("app#1").Restart.Remaining, "the retry is given back")
			assert.Empty(t, restartCommands(m))
			assert.Empty(t, fired, "the timer is stopped")

			setFrozenAt(m, time.Time{})
			m.orchestrateResourceRestart()
			assert.Equal(t, []cmdResourceRestart{{rids: []string{"app#1", "disk#1"}, standby: false}}, restartCommands(m))
			assert.Equal(t, 0, m.state.Resources.Get("app#1").Restart.Remaining)
		})
	}
}

// A resource whose status is undef, as when the status evaluation reached
// its deadline before it read the resource, is not restarted, and keeps its
// restart count: a reset would give back the restarts used, and arm the
// monitor action again, for a resource whose status is not read. The
// resource keeps its count also when its provisioned flag is false or when
// it is flagged stopped, the cases that reset the count of a resource whose
// status is read.
func TestAResourceUndefKeepsItsRestartCount(t *testing.T) {
	cases := map[string]resource.Status{
		"undef":                  {Status: status.Undef},
		"undef, not provisioned": {Status: status.Undef, IsProvisioned: resource.ProvisionStatus{State: provisioned.False}},
		"undef, flagged stopped": {Status: status.Undef, IsStopped: true},
		"undef, flagged stopped, not provisioned": {Status: status.Undef, IsStopped: true, IsProvisioned: resource.ProvisionStatus{State: provisioned.False}},
	}
	for name, rStatus := range cases {
		t.Run(name, func(t *testing.T) {
			m := newRestartTestManager(status.Warn, status.Down)
			m.regularResourceOrchestrate.log = m.log
			m.standbyResourceOrchestrate.log = m.log
			m.regularResourceOrchestrate.scheduled = map[string]bool{"app#1": false}
			m.standbyResourceOrchestrate.scheduled = make(map[string]bool)
			m.state.Resources = instance.ResourceMonitors{}
			executedAt := time.Now().Add(-time.Minute)
			m.state.MonitorActionExecutedAt = executedAt
			rcfg := &instance.ResourceConfig{IsMonitored: true, Restart: 2}
			rmon := &instance.ResourceMonitor{Restart: &instance.ResourceMonitorRestart{Remaining: 0}}
			m.state.Resources.Set("app#1", *rmon)
			needRestart, needMonitorAction, err := m.orchestrateResourcePlan("app#1", rcfg, rmon, rStatus, true)
			assert.NoError(t, err)
			assert.False(t, needRestart)
			assert.False(t, needMonitorAction)
			assert.Equal(t, 0, rmon.Restart.Remaining, "the restarts used are not given back")
			if got := m.state.Resources.Get("app#1"); assert.NotNil(t, got) {
				assert.Equal(t, 0, got.Restart.Remaining, "the restarts used are not given back")
			}
			assert.Equal(t, executedAt, m.state.MonitorActionExecutedAt, "the monitor action is not armed again")
			assert.False(t, m.regularResourceOrchestrate.alreadyScheduled("app#1"), "a planned restart is cancelled")
		})
	}
}

// A restart planned for a resource down took a retry. When the next status
// of the resource is undef, the restart is dropped before it runs, and the
// retry is given back: the restart never ran. Not given back, the resource
// with one restart is left with none, and its next down calls the monitor
// action with no restart attempted.
func TestAnUndefStatusGivesBackTheRetryOfAPlannedRestart(t *testing.T) {
	m := newRestartTestManager(status.Warn, status.Down)
	m.regularResourceOrchestrate.log = m.log
	m.standbyResourceOrchestrate.log = m.log
	m.regularResourceOrchestrate.scheduled = make(map[string]bool)
	m.standbyResourceOrchestrate.scheduled = make(map[string]bool)
	t.Cleanup(m.regularResourceOrchestrate.cancelSchedule)
	// The restart delay keeps the timer of the restart planned from
	// firing during the test.
	delay := time.Hour
	rcfg := instance.ResourceConfig{IsMonitored: true, Restart: 1, RestartDelay: &delay}
	m.instConfig.ActorConfig = &instance.ActorConfig{Resources: instance.ResourceConfigs{"app#1": rcfg}}
	m.state.Resources = instance.ResourceMonitors{}
	m.state.Resources.Set("app#1", instance.ResourceMonitor{Restart: &instance.ResourceMonitorRestart{Remaining: 1, LastAt: time.Now()}})
	plan := func(s status.T) (needRestart, needMonitorAction bool) {
		t.Helper()
		needRestart, needMonitorAction, err := m.orchestrateResourcePlan("app#1", &rcfg, m.state.Resources.Get("app#1"), resource.Status{Status: s}, true)
		require.NoError(t, err)
		return needRestart, needMonitorAction
	}

	needRestart, needMonitorAction := plan(status.Down)
	require.True(t, needRestart, "down: a restart is planned")
	require.False(t, needMonitorAction)
	m.resourceRestartSchedule(todoMap{"app#1": true}, false)
	require.True(t, m.regularResourceOrchestrate.scheduled["app#1"], "the planning takes a retry")
	require.Equal(t, 0, m.state.Resources.Get("app#1").Restart.Remaining)

	needRestart, needMonitorAction = plan(status.Undef)
	assert.False(t, needRestart)
	assert.False(t, needMonitorAction)
	assert.False(t, m.regularResourceOrchestrate.alreadyScheduled("app#1"), "the restart planned is dropped")
	assert.Equal(t, 1, m.state.Resources.Get("app#1").Restart.Remaining, "the retry is given back")

	needRestart, needMonitorAction = plan(status.Down)
	assert.True(t, needRestart, "down again: a restart is planned")
	assert.False(t, needMonitorAction, "no monitor action with no restart attempted")
}

package scheduler

import (
	"errors"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/provisioned"
	"github.com/opensvc/om3/v3/core/schedule"
	"github.com/opensvc/om3/v3/daemon/daemonsubsystem"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/testhelper"
	"github.com/opensvc/om3/v3/util/file"
)

// testScheduler is a scheduler whose clock the test sets, and whose runs it
// records.
type testScheduler struct {
	*T
	clock time.Time
	runs  chan schedule.Entry
}

func newTestScheduler(t *testing.T) *testScheduler {
	t.Helper()
	testhelper.Setup(t)
	s := &testScheduler{
		T:     New(nil),
		clock: time.Date(2026, 9, 30, 10, 0, 0, 0, time.Local),
		runs:  make(chan schedule.Entry, 100),
	}
	// The runs are waited for, as a run records its last success on its
	// own, and the next test sets up another root.
	t.Cleanup(s.running.Wait)
	s.enabled = true
	s.isCollectorJoinable = true
	s.now = func() time.Time { return s.clock }
	s.exec = func(e schedule.Entry, rids []string) error {
		s.runs <- e
		return nil
	}
	return s
}

// entry declares a schedule entry to the scheduler, as the configuration of
// the node or of an object does, and returns it.
func (s *testScheduler) entry(path naming.Path, key, sched string) schedule.Entry {
	e := schedule.Entry{
		Node: s.localhost,
		Path: path,
		Config: schedule.Config{
			Action:       "status",
			Key:          key,
			Schedule:     sched,
			StatefileKey: key,
		},
	}
	s.schedules.Add(path, e)
	return e
}

func (s *testScheduler) job(t *testing.T, e schedule.Entry) *job {
	t.Helper()
	j, ok := s.jobs.get(e.Path, e.Key)
	require.True(t, ok, "job %s is not planned", e.Key)
	require.GreaterOrEqual(t, j.index, 0, "job %s is known but out of the queue", e.Key)
	return j
}

// ranCount waits for the runs started in the background, and returns how
// many there were.
func (s *testScheduler) ranCount() int {
	s.running.Wait()
	return len(s.runs)
}

var testPath = naming.Path{Namespace: "test", Kind: naming.KindSvc, Name: "sched"}

// A job skipped when it is due is planned for its next period: whatever the
// reason to skip it, it runs again once that reason is gone. It used to be
// left known and unplanned, so it never ran again, and the scheduling that
// follows the events did not plan it either, as it was known.
func TestSkippedJobIsPlannedAgain(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*testScheduler, *schedule.Entry)
	}{
		{"collector not joinable", func(s *testScheduler, e *schedule.Entry) {
			e.RequireCollector = true
			s.schedules.Add(e.Path, *e)
			s.isCollectorJoinable = false
		}},
		{"requirement not met", func(s *testScheduler, e *schedule.Entry) {
			e.Require = "fs#1(up)"
			s.schedules.Add(e.Path, *e)
			s.reqSatisfied.Set(e.Path, e.Key, errors.New("resource fs#1 status is down, required up"))
		}},
		{"not provisioned", func(s *testScheduler, e *schedule.Entry) {
			e.RequireProvisioned = true
			s.schedules.Add(e.Path, *e)
			s.provisioned[e.Path] = false
		}},
		{"not the replication source", func(s *testScheduler, e *schedule.Entry) {
			e.RequireReplicationSource = true
			s.schedules.Add(e.Path, *e)
			s.notSource[e.Path] = "the instance is not up"
		}},
		{"orchestration in progress", func(s *testScheduler, e *schedule.Entry) {
			e.RequireReplicationSource = true
			s.schedules.Add(e.Path, *e)
			s.notSource[e.Path] = ""
			instance.MonitorData.Set(e.Path, s.localhost, &instance.Monitor{GlobalExpect: instance.MonitorGlobalExpectStopped})
			t.Cleanup(func() { instance.MonitorData.Unset(e.Path, s.localhost) })
		}},
		{"node draining", func(s *testScheduler, e *schedule.Entry) {
			e.RequireReplicationSource = true
			s.schedules.Add(e.Path, *e)
			s.notSource[e.Path] = ""
			node.MonitorData.Set(s.localhost, &node.Monitor{LocalExpect: node.MonitorLocalExpectDrained})
			t.Cleanup(func() { node.MonitorData.Unset(s.localhost) })
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestScheduler(t)
			e := s.entry(testPath, "sync#1.schedule", "@10m")
			s.planJob(e, s.clock)
			due := s.job(t, e).entry.NextRunAt

			tc.setup(s, &e)
			s.clock = due
			s.onTick()

			require.Equal(t, 0, s.ranCount(), "a skipped job does not run")
			assert.Equal(t, due.Add(10*time.Minute), s.job(t, e).entry.NextRunAt, "the next period is planned")
		})
	}
}

// A job whose eligibility is read from the status of its instance is held
// while an action of the instance runs, and tried again a moment later rather
// than at its next period: a provision off the leader starts the resources
// and stops them, and a task requiring one up ran in the instant it was.
func TestJobIsHeldDuringAnActionOfItsInstance(t *testing.T) {
	s := newTestScheduler(t)
	e := s.entry(testPath, "task#1.schedule", "@1d")
	e.Require = "fs#1(up)"
	s.schedules.Add(e.Path, e)
	s.reqSatisfied.Set(e.Path, e.Key, nil)
	s.planJob(e, s.clock)
	due := s.job(t, e).entry.NextRunAt

	instance.MonitorData.Set(e.Path, s.localhost, &instance.Monitor{State: instance.MonitorStateProvisionProgress})
	t.Cleanup(func() { instance.MonitorData.Unset(e.Path, s.localhost) })
	s.clock = due
	s.onTick()
	require.Equal(t, 0, s.ranCount(), "held while the instance provisions")
	assert.Equal(t, due.Add(holdRetryDelay), s.job(t, e).entry.NextRunAt, "tried again in a moment, not tomorrow")

	instance.MonitorData.Set(e.Path, s.localhost, &instance.Monitor{State: instance.MonitorStateIdle})
	s.clock = due.Add(holdRetryDelay)
	s.onTick()
	require.Equal(t, 1, s.ranCount(), "runs once the action is over")
}

// The node runs max_parallel jobs at most at once: a job due beyond it is
// held, and tried again a moment later rather than at its next period, and
// so is an event run. Each job is an om process, and a node with many
// objects whose jobs came due together ran them all at once, starving its
// daemon.
func TestJobIsHeldWhileTheNodeRunsMaxParallelJobs(t *testing.T) {
	s := newTestScheduler(t)
	s.maxRunning = 2
	release := make(chan struct{})
	s.exec = func(e schedule.Entry, rids []string) error {
		s.runs <- e
		<-release
		return nil
	}
	var l []schedule.Entry
	for _, name := range []string{"a", "b", "c"} {
		e := s.entry(naming.Path{Namespace: "test", Kind: naming.KindSvc, Name: name}, "status.schedule", "@10m")
		s.planJob(e, s.clock)
		l = append(l, e)
	}
	due := s.job(t, l[0]).entry.NextRunAt
	s.clock = due
	s.onTick()

	for range 2 {
		<-s.runs
	}
	var held schedule.Entry
	for _, e := range l {
		if j := s.job(t, e); j.entry.NextRunAt.Equal(due.Add(holdRetryDelay)) {
			held = j.entry
		}
	}
	require.NotZero(t, held.Path, "a job is held, tried again in a moment, not at its next period")
	assert.Equal(t, 2, int(s.active.Load()))

	config := schedule.Config{
		Action:       "run",
		Key:          "task#1.schedule",
		Schedule:     "@1h",
		StatefileKey: "task#1.schedule",
		On:           []string{"NetworkPeersUpdated"},
	}
	s.scheduleEntries(testPath, []schedule.Config{config})
	// Never run, its scheduled run is due at once: only its event run is
	// looked at.
	s.jobs.del(testPath, config.Key)
	e, ok := s.schedules.Get(testPath, config.Key)
	require.True(t, ok)
	g, err := s.getTrigger(e)
	require.NoError(t, err)
	s.runTrigger(testPath, e, g, s.clock, false)
	assert.Equal(t, s.clock.Add(holdRetryDelay), g.dueAt, "an event run is held as well")

	close(release)
	s.running.Wait()
	assert.Len(t, s.runs, 0, "no third job ran")
	s.clock = due.Add(holdRetryDelay)
	s.onTick()
	require.Equal(t, 2, s.ranCount(), "the held job and the event run run once slots are free")
	ran := map[naming.Path]bool{}
	for range 2 {
		ran[(<-s.runs).Path] = true
	}
	assert.Equal(t, map[naming.Path]bool{held.Path: true, testPath: true}, ran)
}

// A job reading nothing of the instance status is not held by its actions.
func TestJobWithoutRequirementIsNotHeld(t *testing.T) {
	s := newTestScheduler(t)
	e := s.entry(testPath, "status.schedule", "@10m")
	s.planJob(e, s.clock)
	due := s.job(t, e).entry.NextRunAt
	instance.MonitorData.Set(e.Path, s.localhost, &instance.Monitor{State: instance.MonitorStateStartProgress})
	t.Cleanup(func() { instance.MonitorData.Unset(e.Path, s.localhost) })
	s.clock = due
	s.onTick()
	require.Equal(t, 1, s.ranCount())
}

// A job due runs once, and its next run is planned from the time it was due,
// not from the time it was taken, so its runs do not drift.
func TestDueJobRunsAndDoesNotDrift(t *testing.T) {
	s := newTestScheduler(t)
	e := s.entry(naming.Path{}, "asset.schedule", "@10m")
	s.planJob(e, s.clock)
	due := s.job(t, e).entry.NextRunAt

	s.clock = due.Add(2 * time.Second)
	s.onTick()

	require.Equal(t, 1, s.ranCount())
	j := s.job(t, e)
	assert.Equal(t, due, j.entry.LastRunAt)
	assert.Equal(t, due.Add(10*time.Minute), j.entry.NextRunAt)
	assert.True(t, e.GetLastRun().Equal(due), "the last run is recorded: %s", e.GetLastRun())
}

// A job taken late, after the node was suspended for example, runs once, and
// its next run is planned from the time it was taken: the runs it missed are
// not made up in a burst.
func TestLateJobIsNotCaughtUp(t *testing.T) {
	s := newTestScheduler(t)
	e := s.entry(naming.Path{}, "asset.schedule", "@10m")
	s.planJob(e, s.clock)
	due := s.job(t, e).entry.NextRunAt

	s.clock = due.Add(35 * time.Minute)
	s.onTick()
	require.Equal(t, 1, s.ranCount())
	assert.Equal(t, s.clock.Add(10*time.Minute), s.job(t, e).entry.NextRunAt)

	// Nothing else is due now.
	s.onTick()
	assert.Equal(t, 1, s.ranCount())
}

// A job whose schedule was deleted is unplanned when due, not run.
func TestJobOfADeletedScheduleIsUnplanned(t *testing.T) {
	s := newTestScheduler(t)
	e := s.entry(naming.Path{}, "asset.schedule", "@10m")
	s.planJob(e, s.clock)
	s.schedules.Del(e.Path, e.Key)

	s.clock = s.job(t, e).entry.NextRunAt
	s.onTick()

	assert.Equal(t, 0, s.ranCount())
	assert.False(t, s.jobs.has(e.Path, e.Key))
	assert.Nil(t, s.jobs.first())
}

// The loop sleeps until the soonest job is due, and looks at the clock at
// least every maxSleep, so a job due at a wall time is taken within maxSleep
// of it whatever happened to the clock.
func TestNextWake(t *testing.T) {
	s := newTestScheduler(t)
	_, ok := s.nextWake(s.clock)
	assert.False(t, ok, "no job, no wake")

	soon := s.entry(naming.Path{}, "a.schedule", "@10m")
	soon.LastRunAt = s.clock.Add(-10*time.Minute + 30*time.Second)
	s.planJob(soon, s.clock)
	d, ok := s.nextWake(s.clock)
	require.True(t, ok)
	assert.Equal(t, 30*time.Second, d)

	s.jobs.del(soon.Path, soon.Key)
	later := s.entry(naming.Path{}, "b.schedule", "@2h")
	later.LastRunAt = s.clock
	s.planJob(later, s.clock)
	d, _ = s.nextWake(s.clock)
	assert.Equal(t, maxSleep, d)

	d, _ = s.nextWake(s.clock.Add(3 * time.Hour))
	assert.Equal(t, time.Duration(0), d, "a job due in the past is due now")
}

// A job whose schedule has not run yet is due at once.
func TestNeverRunJobIsDueNow(t *testing.T) {
	s := newTestScheduler(t)
	e := s.entry(naming.Path{}, "asset.schedule", "@10m")
	s.planJob(e, s.clock)
	assert.False(t, s.job(t, e).entry.NextRunAt.After(s.clock))
}

// The scheduling that follows the events plans a job when nothing blocks it,
// unplans it when something does, plans it again when that is gone, plans it
// again when its schedule changes, keeping its last run, and unplans it and
// forgets its schedule when it is no longer configured.
func TestScheduleEntries(t *testing.T) {
	s := newTestScheduler(t)
	config := schedule.Config{Action: "pushasset", Key: "asset.schedule", Schedule: "@10m", StatefileKey: "asset", RequireCollector: true}
	path := naming.Path{}

	s.isCollectorJoinable = false
	s.scheduleEntries(path, []schedule.Config{config})
	assert.False(t, s.jobs.has(path, config.Key), "blocked: not planned")

	s.isCollectorJoinable = true
	s.scheduleEntries(path, []schedule.Config{config})
	require.True(t, s.jobs.has(path, config.Key), "unblocked: planned")
	j, _ := s.jobs.get(path, config.Key)
	j.entry.LastRunAt = s.clock.Add(-time.Minute)

	s.isCollectorJoinable = false
	s.scheduleEntries(path, []schedule.Config{config})
	assert.False(t, s.jobs.has(path, config.Key), "blocked again: unplanned")

	s.isCollectorJoinable = true
	s.scheduleEntries(path, []schedule.Config{config})
	require.True(t, s.jobs.has(path, config.Key))

	j, _ = s.jobs.get(path, config.Key)
	last := s.clock.Add(-time.Minute)
	j.entry.LastRunAt = last
	config.Schedule = "@1h"
	s.scheduleEntries(path, []schedule.Config{config})
	j, _ = s.jobs.get(path, config.Key)
	assert.Equal(t, last, j.entry.LastRunAt, "a schedule change keeps the last run")
	assert.Equal(t, last.Add(time.Hour), j.entry.NextRunAt, "and counts the new schedule from it")

	config.Schedule = "@0"
	s.scheduleEntries(path, []schedule.Config{config})
	assert.False(t, s.jobs.has(path, config.Key), "@0: unplanned")

	config.Schedule = "@10m"
	s.scheduleEntries(path, []schedule.Config{config})
	require.True(t, s.jobs.has(path, config.Key))
	s.scheduleEntries(path, nil)
	assert.False(t, s.jobs.has(path, config.Key), "no longer configured: unplanned")
	_, ok := s.schedules.Get(path, config.Key)
	assert.False(t, ok, "and its schedule forgotten")
}

// The queue gives the job due the soonest, whatever the order the jobs were
// planned and unplanned in.
func TestQueueOrder(t *testing.T) {
	q := newJobs()
	base := time.Date(2026, 9, 30, 10, 0, 0, 0, time.UTC)
	offsets := rand.Perm(200)
	for i, offset := range offsets {
		e := schedule.Entry{Config: schedule.Config{Key: time.Duration(i).String()}}
		e.NextRunAt = base.Add(time.Duration(offset) * time.Second)
		q.set(e, base)
	}
	// Unplan some, move some.
	for i := 0; i < 200; i += 3 {
		q.del(naming.Path{}, time.Duration(i).String())
	}
	for i := 1; i < 200; i += 7 {
		j, ok := q.get(naming.Path{}, time.Duration(i).String())
		if !ok {
			continue
		}
		e := j.entry
		e.NextRunAt = base.Add(-time.Duration(i) * time.Second)
		q.set(e, base)
	}
	var prev time.Time
	n := 0
	for _, j := range q.popDue(base.Add(time.Hour)) {
		assert.False(t, j.entry.NextRunAt.Before(prev), "out of order")
		prev = j.entry.NextRunAt
		n++
	}
	assert.Equal(t, q.len(), n, "every job was due")
	assert.Nil(t, q.first())
}

// The maps by object forget an object at once, which they did not: the key
// of an object was never found to delete, so a deleted object left its last
// runs and its requirements behind for the next object of the same name.
func TestPathKeyMapUnsetPath(t *testing.T) {
	m := make(timeMap)
	other := naming.Path{Namespace: "test", Kind: naming.KindSvc, Name: "other"}
	m.Set(testPath, "a", time.Now())
	m.Set(testPath, "b", time.Now())
	m.Set(other, "a", time.Now())
	m.UnsetPath(testPath)
	_, ok := m.Get(testPath, "a")
	assert.False(t, ok)
	_, ok = m.Get(other, "a")
	assert.True(t, ok)
	m.Unset(other, "a")
	assert.Empty(t, m)
}

// The runs require the local instance provisioned, not the object: a peer
// instance not provisioned, as the one of a node joining, leaves the object
// mixed and blocks none of the runs of the provisioned local instance.
func TestProvisionedIsTheLocalInstance(t *testing.T) {
	s := newTestScheduler(t)
	update := func(node string, local, aggregated provisioned.T) {
		s.onObjectStatusUpdated(&msgbus.ObjectStatusUpdated{
			Path:  testPath,
			Value: object.Status{ActorStatus: &object.ActorStatus{Provisioned: aggregated}},
			SrcEv: &msgbus.InstanceStatusUpdated{
				Path:  testPath,
				Node:  node,
				Value: instance.Status{Provisioned: local},
			},
		})
	}
	update(s.localhost, provisioned.True, provisioned.Mixed)
	assert.True(t, s.isProvisioned(testPath), "a peer not provisioned does not count")

	update(s.localhost, provisioned.False, provisioned.Mixed)
	assert.False(t, s.isProvisioned(testPath), "the local instance not provisioned does")

	update("peer", provisioned.True, provisioned.True)
	assert.False(t, s.isProvisioned(testPath), "nor does a peer provisioned")
}

// A run held due for events is dropped when the events of its entry change:
// it was for events the entry no longer runs on. A change of nothing else
// keeps it.
func TestTriggerGoesWithTheEventsItWasFor(t *testing.T) {
	s := newTestScheduler(t)
	config := schedule.Config{
		Action: "run",
		Key:    "task#1.schedule",
		On:     []string{"NetworkPeersUpdated"},
		Pace:   "@30s",
	}
	s.scheduleEntries(testPath, []schedule.Config{config})
	e, ok := s.schedules.Get(testPath, config.Key)
	require.True(t, ok)
	g, err := s.getTrigger(e)
	require.NoError(t, err)
	g.dueAt = s.clock.Add(30 * time.Second)

	config.MaxParallel = 2
	s.scheduleEntries(testPath, []schedule.Config{config})
	_, ok = s.triggers.Get(testPath, config.Key)
	assert.True(t, ok, "a change of something else keeps the run due")

	config.On = []string{"FileInstalled,rid=fs#1"}
	s.scheduleEntries(testPath, []schedule.Config{config})
	_, ok = s.triggers.Get(testPath, config.Key)
	assert.False(t, ok, "a change of the events drops it")
}

// A run the events ask for is a run of the entry: it is its last run, kept
// in its last run file and shown in the listings, and its scheduled run is
// planned from it. An event run skipped is no run.
func TestEventRunIsTheLastRun(t *testing.T) {
	s := newTestScheduler(t)
	config := schedule.Config{
		Action:       "run",
		Key:          "task#1.schedule",
		Schedule:     "@1h",
		StatefileKey: "task#1.schedule",
		On:           []string{"NetworkPeersUpdated"},
		Pace:         "@30s",
	}
	s.scheduleEntries(testPath, []schedule.Config{config})
	e, ok := s.schedules.Get(testPath, config.Key)
	require.True(t, ok)
	planned := s.job(t, e).entry.NextRunAt

	s.clock = s.clock.Add(10 * time.Minute)
	g, err := s.getTrigger(e)
	require.NoError(t, err)
	s.runTrigger(testPath, e, g, s.clock, false)
	require.Equal(t, 1, s.ranCount())

	assert.Equal(t, s.clock.Add(time.Hour), s.job(t, e).entry.NextRunAt, "the scheduled run is planned from the event run")
	assert.True(t, s.clock.Equal(e.GetLastRun()), "the last run file says it")
	exposed := schedule.TableData.GetByPath(testPath)
	require.NotNil(t, exposed)
	for _, x := range *exposed {
		if x.Key == config.Key {
			assert.True(t, s.clock.Equal(x.LastRunAt), "and the listings")
		}
	}
	assert.NotEqual(t, planned, s.job(t, e).entry.NextRunAt)

	e.RequireProvisioned = true
	s.provisioned[testPath] = false
	last := s.clock
	s.clock = s.clock.Add(10 * time.Minute)
	s.runTrigger(testPath, e, g, s.clock, false)
	assert.True(t, last.Equal(e.GetLastRun()), "an event run skipped is no run")
}

// The pace of a trigger made new, as after a daemon restart, counts from the
// last run of the entry: an event coming within it runs the entry at its end,
// not at once.
func TestNewTriggerPacesFromTheLastRun(t *testing.T) {
	s := newTestScheduler(t)
	config := schedule.Config{
		Action:       "run",
		Key:          "task#1.schedule",
		StatefileKey: "task#1.schedule",
		On:           []string{"NetworkPeersUpdated"},
		Pace:         "@30s",
	}
	e := schedule.Entry{Config: config, Node: s.localhost, Path: testPath}
	require.NoError(t, os.MkdirAll(filepath.Dir(e.LastRunFile()), 0755))
	require.NoError(t, e.SetLastRun(s.clock.Add(-10*time.Second)))
	s.scheduleEntries(testPath, []schedule.Config{config})
	e, ok := s.schedules.Get(testPath, config.Key)
	require.True(t, ok)

	g, err := s.getTrigger(e)
	require.NoError(t, err)
	assert.False(t, g.onEvent(s.clock), "an event within the pace of the last run does not run at once")
	assert.True(t, g.dueAt.Equal(s.clock.Add(20*time.Second)), "it runs at the end of the pace: %s", g.dueAt)
}

// A trigger made new for a change of the events of an entry that also has a
// schedule paces from the last scheduled run, which the job holds and the
// last run file says, rather than from the older time of the entry.
func TestRebuiltTriggerPacesFromTheLastScheduledRun(t *testing.T) {
	s := newTestScheduler(t)
	config := schedule.Config{
		Action:       "run",
		Key:          "task#1.schedule",
		Schedule:     "@1h",
		StatefileKey: "task#1.schedule",
		On:           []string{"NetworkPeersUpdated"},
		Pace:         "@30s",
	}
	e := schedule.Entry{Config: config, Node: s.localhost, Path: testPath}
	require.NoError(t, os.MkdirAll(filepath.Dir(e.LastRunFile()), 0755))
	require.NoError(t, e.SetLastRun(s.clock.Add(-2*time.Hour)), "an event run, the time the entry holds")
	s.scheduleEntries(testPath, []schedule.Config{config})
	e, ok := s.schedules.Get(testPath, config.Key)
	require.True(t, ok)
	require.True(t, e.LastRunAt.Equal(s.clock.Add(-2*time.Hour)))
	require.NoError(t, e.SetLastRun(s.clock.Add(-10*time.Second)), "a scheduled run since, the job's")

	config.On = []string{"FileInstalled,rid=fs#1"}
	s.scheduleEntries(testPath, []schedule.Config{config})
	e, ok = s.schedules.Get(testPath, config.Key)
	require.True(t, ok)
	g, err := s.getTrigger(e)
	require.NoError(t, err)
	assert.False(t, g.onEvent(s.clock), "an event within the pace of the scheduled run does not run at once")
	assert.True(t, g.dueAt.Equal(s.clock.Add(20*time.Second)), "it runs at the end of the pace: %s", g.dueAt)
}

// The update jobs of an object due in the same tick run in one exec, their
// resources selected together: run apart, the later waited for the earlier
// on the lock of the object, and failed when its sync lasted longer than the
// lock is waited for. Each records its last run and its last success. A job
// of another action, or of another object, runs on its own.
func TestUpdatesOfAnObjectDueAtOnceRunTogether(t *testing.T) {
	s := newTestScheduler(t)
	type ran struct {
		path naming.Path
		key  string
		rids []string
	}
	runs := make(chan ran, 10)
	s.exec = func(e schedule.Entry, rids []string) error {
		runs <- ran{e.Path, e.Key, rids}
		return nil
	}
	other := naming.Path{Namespace: "test", Kind: naming.KindSvc, Name: "other"}
	entry := func(p naming.Path, key, action string) schedule.Entry {
		e := s.entry(p, key, "@10m")
		e.Action = action
		s.schedules.Add(p, e)
		s.planJob(e, s.clock)
		return e
	}
	sync1 := entry(testPath, "sync#1.schedule", "update")
	sync2 := entry(testPath, "sync#2.schedule", "update")
	task := entry(testPath, "task#1.schedule", "run")
	otherSync := entry(other, "sync#1.schedule", "update")
	due := s.job(t, sync1).entry.NextRunAt

	s.clock = due
	s.onTick()
	s.running.Wait()
	close(runs)
	got := make(map[string]ran)
	for r := range runs {
		got[r.path.String()+" "+r.key] = r
	}
	require.Len(t, got, 3, "%v", got)
	together, ok := got[testPath.String()+" sync#1.schedule"]
	require.True(t, ok, "%v", got)
	assert.Equal(t, []string{"sync#1", "sync#2"}, together.rids, "the updates of the object in one exec")
	assert.Nil(t, got[testPath.String()+" task#1.schedule"].rids, "a run job on its own")
	assert.Nil(t, got[other.String()+" sync#1.schedule"].rids, "the update of another object on its own")
	for _, e := range []schedule.Entry{sync1, sync2, task, otherSync} {
		assert.True(t, e.GetLastRun().Equal(due), "%s records its last run", e.Key)
		assert.Equal(t, due.Add(10*time.Minute), s.job(t, e).entry.NextRunAt, "%s planned for its next period", e.Key)
	}
	assert.True(t, file.ModTime(sync2.LastSuccessFile()).Equal(due), "the jobs run together record their last success")
}

// The argv of the update jobs run together selects their resources.
func TestCmdArgsForTheUpdatesRunTogether(t *testing.T) {
	e := schedule.Entry{Path: testPath, Config: schedule.Config{Action: "update", Key: "sync#1.schedule"}}
	argv, err := CmdArgsFor(e, []string{"sync#1", "sync#2"})
	require.NoError(t, err)
	assert.Equal(t, []string{testPath.String(), "instance", "update", "--rid", "sync#1,sync#2"}, argv)
	argv, err = CmdArgsFor(e, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{testPath.String(), "instance", "update", "--rid", "sync#1"}, argv)
}

// The update jobs of an object due at once are held together when one of
// them is: held alone, it ran a moment after the others, its period shifted
// from theirs, and apart from them from then on.
func TestUpdatesOfAnObjectDueAtOnceAreHeldTogether(t *testing.T) {
	s := newTestScheduler(t)
	type ran struct {
		key  string
		rids []string
	}
	runs := make(chan ran, 10)
	s.exec = func(e schedule.Entry, rids []string) error {
		runs <- ran{e.Key, rids}
		return nil
	}
	entry := func(key, require string) schedule.Entry {
		e := s.entry(testPath, key, "@10m")
		e.Action = "update"
		e.Require = require
		s.schedules.Add(testPath, e)
		s.reqSatisfied.Set(testPath, key, nil)
		s.planJob(e, s.clock)
		return e
	}
	sync1 := entry("sync#1.schedule", "")
	sync2 := entry("sync#2.schedule", "fs#1(up)")
	due := s.job(t, sync1).entry.NextRunAt

	instance.MonitorData.Set(testPath, s.localhost, &instance.Monitor{State: instance.MonitorStateProvisionProgress})
	t.Cleanup(func() { instance.MonitorData.Unset(testPath, s.localhost) })
	s.clock = due
	s.onTick()
	s.running.Wait()
	require.Len(t, runs, 0, "sync#1 is held with sync#2")
	for _, e := range []schedule.Entry{sync1, sync2} {
		assert.Equal(t, due.Add(holdRetryDelay), s.job(t, e).entry.NextRunAt, "%s tried again in a moment", e.Key)
	}

	instance.MonitorData.Set(testPath, s.localhost, &instance.Monitor{State: instance.MonitorStateIdle})
	s.clock = due.Add(holdRetryDelay)
	s.onTick()
	s.running.Wait()
	require.Len(t, runs, 1)
	assert.Equal(t, []string{"sync#1", "sync#2"}, (<-runs).rids, "run together once the action is over")
	for _, e := range []schedule.Entry{sync1, sync2} {
		assert.Equal(t, s.job(t, sync1).entry.NextRunAt, s.job(t, e).entry.NextRunAt, "%s keeps the period of the others", e.Key)
	}
}

// A change of the cluster configuration of the node runs the entries on
// ClusterConfigUpdated, as a task installing again the files rendered from
// the networks or the dns settings, and no entry on another event.
func TestAClusterConfigChangeRunsTheEntriesOnIt(t *testing.T) {
	s := newTestScheduler(t)
	s.enabled = true
	s.scheduleEntries(testPath, []schedule.Config{
		{Action: "run", Key: "task#refresh.schedule", On: []string{"ClusterConfigUpdated"}, Pace: "@10s"},
		{Action: "run", Key: "task#peers.schedule", On: []string{"NetworkPeersUpdated"}, Pace: "@10s"},
	})
	s.onClusterConfigUpdated(&msgbus.ClusterConfigUpdated{Node: s.localhost})
	assert.Equal(t, 1, s.ranCount(), "the entry on ClusterConfigUpdated alone")
}

// An array object is no actor, and has a job all the same, the push of its
// configuration: its configuration plans it, as the one of an actor does,
// and a configuration of another object that is no actor plans nothing.
func TestTheJobOfAnArrayObjectIsPlanned(t *testing.T) {
	s := newTestScheduler(t)
	arrayPath := naming.Path{Namespace: naming.NsSys, Kind: naming.KindArray, Name: "a1"}
	cfg := instance.Config{
		Path:      arrayPath,
		Schedules: []schedule.Config{{Action: "pusharray", Key: "schedule", Schedule: "@1d", StatefileKey: "last_push", RequireCollector: true}},
	}
	instance.ConfigData.Set(arrayPath, s.localhost, &cfg)
	t.Cleanup(func() { instance.ConfigData.Unset(arrayPath, s.localhost) })
	s.onObjectStatusUpdated(&msgbus.ObjectStatusUpdated{
		Path:  arrayPath,
		SrcEv: &msgbus.InstanceConfigUpdated{Path: arrayPath, Node: s.localhost, Value: cfg},
	})
	assert.True(t, s.jobs.has(arrayPath, "schedule"), "the push of the array is planned")

	secPath := naming.Path{Namespace: "test", Kind: naming.KindSec, Name: "s1"}
	assert.False(t, s.onInstanceConfigUpdated(&msgbus.InstanceConfigUpdated{Path: secPath, Node: s.localhost, Value: instance.Config{Path: secPath}}), "a sec has no job")
}

// A job one instance runs, as the push of an array object, is run by the
// first node of the scope of the object that is up and reaches the
// collector, and by the next one when that node is gone or no longer
// reaches the collector.
func TestAOneInstanceJobRunsOnTheFirstNodeUp(t *testing.T) {
	s := newTestScheduler(t)
	peer := "peer1"
	arrayPath := naming.Path{Namespace: naming.NsSys, Kind: naming.KindArray, Name: "a1"}
	config := schedule.Config{Action: "pusharray", Key: "schedule", Schedule: "@1d", StatefileKey: "last_push", RequireCollector: true, OneInstance: true}
	instance.ConfigData.Set(arrayPath, s.localhost, &instance.Config{Path: arrayPath, Scope: []string{peer, s.localhost}, Schedules: []schedule.Config{config}})
	node.MonitorData.Set(peer, &node.Monitor{State: node.MonitorStateIdle})
	node.MonitorData.Set(s.localhost, &node.Monitor{State: node.MonitorStateIdle})
	t.Cleanup(func() {
		instance.ConfigData.Unset(arrayPath, s.localhost)
		node.MonitorData.Unset(peer)
		node.MonitorData.Unset(s.localhost)
	})
	s.collectors = map[string]daemonsubsystem.Collector{
		peer:        {Status: daemonsubsystem.Status{State: "speaker-candidate"}, Speaker: s.localhost},
		s.localhost: {Status: daemonsubsystem.Status{State: "speaker"}},
	}

	s.scheduleObject(arrayPath)
	assert.False(t, s.jobs.has(arrayPath, config.Key), "the peer is first in the scope: it runs the job")
	e, _ := s.schedules.Get(arrayPath, config.Key)
	assert.Equal(t, "runs on "+peer, e.Reason, "the listings say why the job has no next run")

	node.MonitorData.Set(peer, &node.Monitor{State: node.MonitorStateMaintenance})
	s.onNodeMonitorUpdated(&msgbus.NodeMonitorUpdated{Node: peer, Value: node.Monitor{State: node.MonitorStateMaintenance}})
	assert.True(t, s.jobs.has(arrayPath, config.Key), "the peer in maintenance runs no job: this node does")

	node.MonitorData.Set(peer, &node.Monitor{State: node.MonitorStateIdle})
	s.onNodeMonitorUpdated(&msgbus.NodeMonitorUpdated{Node: peer, Value: node.Monitor{State: node.MonitorStateIdle}})
	assert.False(t, s.jobs.has(arrayPath, config.Key), "the peer back: it runs the job again")

	node.MonitorData.Set(peer, &node.Monitor{State: node.MonitorStateShutdownSuccess})
	s.onNodeMonitorUpdated(&msgbus.NodeMonitorUpdated{Node: peer, Value: node.Monitor{State: node.MonitorStateShutdownSuccess}})
	assert.True(t, s.jobs.has(arrayPath, config.Key), "the peer shut down, its heartbeat not yet stale: this node runs the job")

	node.MonitorData.Set(peer, &node.Monitor{State: node.MonitorStateShutdownFailure})
	s.onNodeMonitorUpdated(&msgbus.NodeMonitorUpdated{Node: peer, Value: node.Monitor{State: node.MonitorStateShutdownFailure}})
	assert.False(t, s.jobs.has(arrayPath, config.Key), "the peer whose shutdown failed is up and schedules: it runs the job")

	node.MonitorData.Unset(peer)
	s.onNodeMonitorDeleted(&msgbus.NodeMonitorDeleted{Node: peer})
	assert.True(t, s.jobs.has(arrayPath, config.Key), "the peer gone: this node runs the job")
	e, _ = s.schedules.Get(arrayPath, config.Key)
	assert.Empty(t, e.Reason, "a job planned has no reason")

	node.MonitorData.Set(peer, &node.Monitor{State: node.MonitorStateIdle})
	s.onNodeMonitorUpdated(&msgbus.NodeMonitorUpdated{Node: peer, Value: node.Monitor{State: node.MonitorStateIdle}})
	require.False(t, s.jobs.has(arrayPath, config.Key), "the peer back")
	s.onDaemonCollectorUpdated(&msgbus.DaemonCollectorUpdated{Node: peer, Value: daemonsubsystem.Collector{Status: daemonsubsystem.Status{State: "disabled"}}})
	require.True(t, s.isCollectorJoinable, "this node still reaches the collector")
	assert.True(t, s.jobs.has(arrayPath, config.Key), "the peer up and not reaching the collector: this node runs the job")
}

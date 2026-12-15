package scheduler

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/opensvc/om3/v3/core/driver"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/kwoption"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/provisioned"
	"github.com/opensvc/om3/v3/core/resourceid"
	"github.com/opensvc/om3/v3/core/resourcereqs"
	"github.com/opensvc/om3/v3/core/schedule"
	"github.com/opensvc/om3/v3/core/topology"
	"github.com/opensvc/om3/v3/daemon/daemondata"
	"github.com/opensvc/om3/v3/daemon/daemonsubsystem"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/funcopt"
	"github.com/opensvc/om3/v3/util/hostname"
	"github.com/opensvc/om3/v3/util/metricsreg"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/pubsub"
	"github.com/opensvc/om3/v3/util/runfiles"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

type (
	T struct {
		ctx       context.Context
		cancel    context.CancelFunc
		log       *plog.Logger
		localhost string
		databus   *daemondata.T
		publisher pubsub.Publisher

		jobs    jobs
		enabled bool

		// timer wakes the loop when the soonest job is due, or after
		// maxSleep at most.
		timer *time.Timer

		// now and exec are the clock and the job runner, which the tests
		// replace.
		now  func() time.Time
		exec func(e schedule.Entry, rids []string) error

		provisioned map[naming.Path]bool
		failover    map[naming.Path]bool

		// notSource says why the local instance of an object is not
		// the one its data is replicated from, "" when it is, for the
		// jobs requiring the replication source. It is updated from
		// the local InstanceStatusUpdated events.
		notSource map[naming.Path]string

		// localStatus is the last status of the local instance of each
		// object, the requirements of its jobs are evaluated from.
		localStatus         map[naming.Path]instance.Status
		schedules           Schedules
		isCollectorJoinable bool

		// collectors is the last collector status of each node: the one of
		// the speaker says whether the collector answers.
		collectors map[string]daemonsubsystem.Collector

		wg sync.WaitGroup

		// running counts the jobs running in the background.
		running sync.WaitGroup

		// active is the number of jobs running in the background, which
		// maxRunning bounds.
		active atomic.Int32

		subQS pubsub.QueueSizer

		status daemonsubsystem.Scheduler

		// maxRunning is the number of jobs the node runs at most at once,
		// the node max_parallel. A job due beyond it is held, not started:
		// each job is an om process, and the node runs them all at once
		// otherwise, when many objects have one due together.
		maxRunning int

		// lastRunOnAllPeers stores the schedule most recent run time
		// whatever the node. Used to avoid running again too soon
		// after a failover.
		//
		// This map is updated from the InstanceStatusUpdated events
		// received via ObjectStatusUpdated.SrcEv for peers and from
		// job execution for the local node.
		lastRunOnAllPeers timeMap

		// lastRunOnFileAt stores the time of the last_run_on file of a
		// resource, as written or read last: a peer says the same last
		// run in each of its status updates, and the file was written
		// again each time.
		lastRunOnFileAt timeMap

		// reqSatisfied stores which schedule entry has unsatisfied
		// requirements, blocking its scheduling.
		//
		// This map is updated from the InstanceStatusUpdated events
		// received via ObjectStatusUpdated.SrcEv for the local node.
		reqSatisfied errMap

		// triggers paces the runs the on events of the entries ask for.
		triggers triggerMap
	}

	Schedules map[naming.Path]map[string]schedule.Entry

	// pathKeyMap holds a value per object and schedule key.
	pathKeyMap[V any] map[naming.Path]map[string]V

	timeMap = pathKeyMap[time.Time]
	errMap  = pathKeyMap[error]
)

const (
	// maxSleep is the longest the loop sleeps without looking at the
	// clock. The timers count the time elapsed, which a suspend or a step
	// of the wall clock leaves behind: a job due at a wall time is taken
	// within maxSleep of it whatever happened to the clock meanwhile.
	maxSleep = time.Minute

	// lateTolerance is how late a job is taken and still counts as on
	// time. The next run of a job taken on time is planned from the time
	// it was due, so its runs do not drift. The next run of a job taken
	// later is planned from the time it is taken: the runs it missed, while
	// the node was suspended for example, are not made up in a burst.
	lateTolerance = 10 * time.Second

	// holdRetryDelay is how soon a job held back by an action of its
	// instance is tried again.
	holdRetryDelay = time.Second
)

var (
	incompatibleNodeMonitorStatus = map[node.MonitorState]any{
		node.MonitorStateInit:             nil,
		node.MonitorStateMaintenance:      nil,
		node.MonitorStateRejoin:           nil,
		node.MonitorStateShutdownProgress: nil,
		node.MonitorStateUpgrade:          nil,
	}

	// The two object scoped counters carry a path label, so they grow
	// with the cluster: 288 of the 292 scheduler series on a 103 object
	// cluster. They go to /metrics/scheduler.
	jobRunByPathKeyCount = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "opensvc",
			Subsystem: "scheduler",
			Name:      "object_job_runs_total",
			Help:      "The number of schedule entry runs, by object and schedule key",
		}, []string{"action", "path", "key"})

	jobRunByPathCount = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "opensvc",
			Subsystem: "scheduler",
			Name:      "object_runs_total",
			Help:      "The number of schedule entry runs, by object",
		}, []string{"action", "path"})

	// jobRunCount is bounded by the number of actions, so it stays on the
	// default registry, where it is the hint: a rise in failures or a
	// flat line where runs were expected is what sends you to
	// /metrics/scheduler to find which object.
	jobRunCount = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "opensvc",
			Subsystem: "scheduler",
			Name:      "runs_total",
			Help:      "The number of schedule entry runs, by action (per object at /metrics/scheduler)",
		}, []string{"action"})
)

func init() {
	metricsreg.Scheduler.MustRegister(jobRunByPathKeyCount, jobRunByPathCount)
}

func (t Schedules) Del(path naming.Path, key string) {
	if m, ok := t[path]; ok {
		delete(m, key)
	}
}

func (t Schedules) DelPath(path naming.Path) {
	delete(t, path)
}

func (t Schedules) Add(path naming.Path, e schedule.Entry) {
	if _, ok := t[path]; !ok {
		t[path] = make(map[string]schedule.Entry)
	}
	t[path][e.Key] = e
}

func (t Schedules) Table(path naming.Path) (l schedule.Table) {
	m, ok := t[path]
	if !ok {
		return
	}
	for _, entry := range m {
		l = append(l, entry)
	}
	return
}

func (t Schedules) Get(path naming.Path, k string) (schedule.Entry, bool) {
	if m, ok := t[path]; !ok {
		return schedule.Entry{}, false
	} else if e, ok := m[k]; !ok {
		return schedule.Entry{}, false
	} else {
		return e, true
	}
}

func New(subQS pubsub.QueueSizer, opts ...funcopt.O) *T {
	t := &T{
		log:               plog.NewDefaultLogger().Attr("pkg", "daemon/scheduler").WithPrefix("daemon: scheduler: "),
		localhost:         hostname.Hostname(),
		jobs:              newJobs(),
		now:               time.Now,
		schedules:         make(Schedules),
		failover:          make(map[naming.Path]bool),
		provisioned:       make(map[naming.Path]bool),
		notSource:         make(map[naming.Path]string),
		localStatus:       make(map[naming.Path]instance.Status),
		subQS:             subQS,
		lastRunOnAllPeers: make(timeMap),
		lastRunOnFileAt:   make(timeMap),
		reqSatisfied:      make(errMap),
		triggers:          make(triggerMap),

		status: daemonsubsystem.Scheduler{
			Status:     daemonsubsystem.Status{CreatedAt: time.Now(), ID: "scheduler"},
			MaxRunning: 5,
		},
		maxRunning: 5,
	}
	t.exec = t.action
	if err := funcopt.Apply(t, opts...); err != nil {
		t.log.Errorf("init: %s", err)
		return nil
	}
	return t
}

func (t *T) peerInstanceLastRun(e schedule.Entry) time.Time {
	if e.Path.IsZero() {
		return time.Time{}
	}
	if !t.isFailover(e.Path) {
		return time.Time{}
	}
	if e.Config.Require == "" {
		return time.Time{}
	}
	if strings.Contains(e.Config.Require, "down") {
		return time.Time{}
	}
	if strings.Contains(e.Config.Require, "warn") {
		return time.Time{}
	}
	lastRunOnAllPeers, ok := t.lastRunOnAllPeers.Get(e.Path, e.Key)
	if !ok {
		return time.Time{}
	}
	return lastRunOnAllPeers
}

func (t *T) jobLogger(e schedule.Entry) *plog.Logger {
	logger := naming.LogWithPath(t.log, e.Path)
	return logger.AddPrefix(e.LogPrefix())
}

func (t *T) isFailover(path naming.Path) bool {
	isFailover, hasFailover := t.failover[path]
	return hasFailover && isFailover
}

func (t *T) isProvisioned(path naming.Path) bool {
	isProvisioned, hasProvisioned := t.provisioned[path]
	return hasProvisioned && isProvisioned
}

// planJob plans the entry to run at the next time its schedule allows after
// its last run, in place of the job planned for its key.
//
// An entry that can not be planned, whose schedule has no next date or can
// not be read, is unplanned rather than left planned for a time that never
// comes: a job planned is a job that will be taken.
func (t *T) planJob(e schedule.Entry, now time.Time) {
	logger := t.jobLogger(e)
	if e.LastRunAt.IsZero() {
		// after daemon start: the last run is read from the last run file
		e.LastRunAt = e.GetLastRun()
	}
	if tm := t.peerInstanceLastRun(e); e.LastRunAt.Before(tm) {
		logger.Infof("adjust schedule entry last run time: %s => %s", e.LastRunAt, tm)
		e.LastRunAt = tm
	}
	next, _, err := e.GetNextAt(now)
	switch {
	case err != nil:
		logger.Warnf("unschedule (failed to find a next date: %s)", err)
		t.jobs.del(e.Path, e.Key)
		return
	case next.IsZero():
		logger.Infof("unschedule (no next date)")
		t.jobs.del(e.Path, e.Key)
		return
	}
	if !e.LastRunAt.IsZero() && !next.After(e.LastRunAt) {
		// A schedule answering its last run as its next one would have
		// the loop take the job again and again without sleeping.
		next = e.LastRunAt.Add(time.Second)
	}
	if next.Before(now) {
		// A date already past is taken as soon as possible, not dropped.
		next = now
	}
	e.NextRunAt = next
	t.jobs.set(e, now)
	logger.Tracef("next at %s (in %s)", next, next.Sub(now))
}

// onTick takes the jobs that are due.
//
// The update jobs of an object due in the same tick run in one exec, its
// resources selected together: run apart, they meet on the lock of the
// object, the later waiting for the earlier, and failing when its sync
// lasts longer than the lock is waited for. Run together, the syncs copying
// snapshots take them at one moment.
func (t *T) onTick() {
	now := t.now()
	updates := make(map[naming.Path][]*job)
	paths := make([]naming.Path, 0)
	for _, j := range t.jobs.popDue(now) {
		if j.entry.Action != "update" || j.entry.Path.IsZero() {
			t.onJobDue(j, now)
			continue
		}
		if _, ok := updates[j.entry.Path]; !ok {
			paths = append(paths, j.entry.Path)
		}
		updates[j.entry.Path] = append(updates[j.entry.Path], j)
	}
	for _, p := range paths {
		t.onUpdatesDue(updates[p], now)
	}
	t.onTriggersDue(now)
}

// onUpdatesDue takes the update jobs of an object due in the same tick, and
// runs together the ones to run.
//
// They are held together: one of them held while the others run would be
// tried again a moment later, its period shifted from theirs, and run apart
// from them from then on.
func (t *T) onUpdatesDue(l []*job, now time.Time) {
	if t.holdTogether(l, now) {
		return
	}
	admitted := make([]admittedJob, 0, len(l))
	for _, j := range l {
		if a, ok := t.admitJob(j, now); ok {
			admitted = append(admitted, a)
		}
	}
	switch len(admitted) {
	case 0:
	case 1:
		t.run(admitted[0].entry, admitted[0].last, admitted[0].logger)
	default:
		t.runTogether(admitted)
	}
}

// holdTogether holds all the jobs of l when one of them is held, as
// admitJob would hold it, and says whether it did. A job whose schedule is
// deleted is left to admitJob, which unschedules it.
func (t *T) holdTogether(l []*job, now time.Time) bool {
	type held struct {
		due, e schedule.Entry
	}
	reason := t.fullReason()
	debug := reason != ""
	hl := make([]held, 0, len(l))
	for _, j := range l {
		e, ok := t.schedules.Get(j.entry.Path, j.entry.Key)
		if !ok {
			continue
		}
		hl = append(hl, held{due: j.entry, e: e})
		if reason == "" {
			reason = t.holdReason(e)
		}
	}
	if reason == "" {
		return false
	}
	for _, j := range l {
		if _, ok := t.schedules.Get(j.entry.Path, j.entry.Key); !ok {
			t.admitJob(j, now)
		}
	}
	for _, h := range hl {
		if logger := t.jobLogger(h.e); debug {
			// As in admitJob, many jobs are held together while the
			// node is full: not logged above the debug level.
			logger.Debugf("hold (%s)", reason)
		} else {
			logger.Infof("hold (%s)", reason)
		}
		t.holdJob(h.due, h.e, now)
	}
	return true
}

// armTimer sets the timer to wake the loop when the soonest job is due, and
// after maxSleep at most.
func (t *T) armTimer() {
	if t.timer == nil {
		return
	}
	d, ok := t.nextWake(t.now())
	if !ok {
		t.timer.Stop()
		return
	}
	t.timer.Reset(d)
}

// nextWake returns how long the loop may sleep before a job is due, and
// false when no job is planned.
func (t *T) nextWake(now time.Time) (time.Duration, bool) {
	next, ok := t.nextTriggerAt()
	if j := t.jobs.first(); j != nil && (!ok || j.entry.NextRunAt.Before(next)) {
		next, ok = j.entry.NextRunAt, true
	}
	if !ok {
		return 0, false
	}
	return max(0, min(next.Sub(now), maxSleep)), true
}

// onJobDue takes a job that is due: it plans the next run of the job, then
// runs it, unless something says to skip this run.
//
// The next run is planned before anything else, so that no reason to skip
// this run leaves the job unplanned: a job skipped because a sync conflicted
// with an orchestration, or because its node was being drained, runs again
// at its next period.
func (t *T) onJobDue(j *job, now time.Time) {
	if a, ok := t.admitJob(j, now); ok {
		t.run(a.entry, a.last, a.logger)
	}
}

// admittedJob is a job due that is to run: its entry, the last run it
// records, and its logger.
type admittedJob struct {
	entry  schedule.Entry
	last   time.Time
	logger *plog.Logger
}

// admitJob takes a job that is due, as onJobDue says, and says whether it
// is to run, rather than run it: the caller runs it, alone or with the
// other update jobs of its object due in the same tick.
func (t *T) admitJob(j *job, now time.Time) (admittedJob, bool) {
	due := j.entry
	e, ok := t.schedules.Get(due.Path, due.Key)
	if !ok {
		t.jobLogger(due).Infof("unschedule (schedule deleted)")
		t.jobs.del(due.Path, due.Key)
		return admittedJob{}, false
	}
	logger := t.jobLogger(e)

	if tm := t.peerInstanceLastRun(e); due.LastRunAt.Before(tm) {
		logger.Infof("skip (ran on a peer at %s)", tm)
		e.LastRunAt = tm
		t.planJob(e, now)
		t.updateExposedSchedules(e.Path)
		return admittedJob{}, false
	}

	if reason := t.holdReason(e); reason != "" {
		// The action ends in moments, and the job is due: it is tried
		// again then, not at its next period, which for a daily job
		// due during a start would skip a day.
		logger.Infof("hold (%s)", reason)
		t.holdJob(due, e, now)
		return admittedJob{}, false
	}
	if reason := t.fullReason(); reason != "" {
		// As above, a job ends in moments. Many jobs are held together
		// then, and tried again every holdRetryDelay: not logged above
		// the debug level.
		logger.Debugf("hold (%s)", reason)
		t.holdJob(due, e, now)
		return admittedJob{}, false
	}

	last := due.NextRunAt
	if now.Sub(last) > lateTolerance {
		last = now
	}
	e.LastRunAt = last
	t.planJob(e, now)
	t.updateExposedSchedules(e.Path)

	if reason := t.skipReason(e); reason != "" {
		logger.Infof("skip (%s)", reason)
		return admittedJob{}, false
	}
	if n, err := t.runningCount(e); err != nil {
		logger.Warnf("skip (%s)", err)
		return admittedJob{}, false
	} else if n >= e.MaxParallel {
		logger.Infof("skip (%d/%d jobs already running)", n, e.MaxParallel)
		return admittedJob{}, false
	}

	// Update the by-node last run cache
	t.lastRunOnAllPeers.Set(e.Path, e.Key, last)

	return admittedJob{entry: e, last: last, logger: logger}, true
}

// holdJob plans the job e, due as due, to be tried again in holdRetryDelay,
// its last run left as it was.
func (t *T) holdJob(due, e schedule.Entry, now time.Time) {
	e.LastRunAt = due.LastRunAt
	e.NextRunAt = now.Add(holdRetryDelay)
	t.jobs.set(e, now)
	t.updateExposedSchedules(e.Path)
}

// fullReason says why the node runs no more job for now, "" when it can run
// one: it runs maxRunning at most at once.
func (t *T) fullReason() string {
	if n := int(t.active.Load()); n >= t.maxRunning {
		return fmt.Sprintf("%d/%d node jobs running", n, t.maxRunning)
	}
	return ""
}

// run runs the job in the background.
//
// The last run is recorded before the run starts, so a daemon restarted
// while the job runs does not run it again at once. The last success is
// recorded once it succeeded.
func (t *T) run(e schedule.Entry, last time.Time, logger *plog.Logger) {
	if err := e.SetLastRun(last); err != nil {
		logger.Errorf("on update last run: %s", err)
	}
	jobRunCount.WithLabelValues(e.Action).Inc()
	jobRunByPathCount.WithLabelValues(e.Action, e.Path.String()).Inc()
	jobRunByPathKeyCount.WithLabelValues(e.Action, e.Path.String(), e.Key).Inc()
	t.running.Add(1)
	t.active.Add(1)
	go func() {
		defer t.running.Done()
		defer t.active.Add(-1)
		if err := t.exec(e, nil); err != nil {
			logger.Errorf("on exec: %s", err)
		} else if err := e.SetLastSuccess(last); err != nil {
			// remember last success, for users benefit
			logger.Errorf("on update last success: %s", err)
		}
	}()
}

// runTogether runs the update jobs of one object in one exec, their
// resources selected together, in the background: each records its own last
// run, before the run, and its own last success, once the run succeeded. The
// exec logs its runs when one of the jobs asks it.
func (t *T) runTogether(l []admittedJob) {
	slices.SortFunc(l, func(a, b admittedJob) int { return strings.Compare(a.entry.RID(), b.entry.RID()) })
	rids := make([]string, len(l))
	e := l[0].entry
	for i, a := range l {
		rids[i] = a.entry.RID()
		e.Log = e.Log || a.entry.Log
		if err := a.entry.SetLastRun(a.last); err != nil {
			a.logger.Errorf("on update last run: %s", err)
		}
		jobRunCount.WithLabelValues(a.entry.Action).Inc()
		jobRunByPathCount.WithLabelValues(a.entry.Action, a.entry.Path.String()).Inc()
		jobRunByPathKeyCount.WithLabelValues(a.entry.Action, a.entry.Path.String(), a.entry.Key).Inc()
	}
	t.loggerWithPath(e.Path).Infof("update %s together, due at once", strings.Join(rids, " "))
	t.running.Add(1)
	t.active.Add(1)
	go func() {
		defer t.running.Done()
		defer t.active.Add(-1)
		if err := t.exec(e, rids); err != nil {
			t.loggerWithPath(e.Path).Errorf("on exec of %s: %s", strings.Join(rids, " "), err)
			return
		}
		for _, a := range l {
			if err := a.entry.SetLastSuccess(a.last); err != nil {
				a.logger.Errorf("on update last success: %s", err)
			}
		}
	}()
}

// blockReason says why the entry can not be scheduled, "" when it can.
//
// These are the conditions the scheduler follows from the events: a job is
// planned when they are met and unplanned when one is not. They are checked
// again when the job is due, to skip a run an event not yet received would
// have unplanned.
func (t *T) blockReason(e schedule.Entry) string {
	if e.RequireCollector && !t.isCollectorJoinable {
		return "collector not joinable"
	}
	if e.Path.IsZero() {
		return ""
	}
	if e.OneInstance {
		switch n := t.oneInstanceNode(e); n {
		case t.localhost:
		case "":
			return "no node of the scope up to run it"
		default:
			return "runs on " + n
		}
	}
	if e.RequireReplicationSource {
		reason, ok := t.notSource[e.Path]
		switch {
		case !ok:
			return "replication source not yet evaluated"
		case reason != "":
			return "not the replication source: " + reason
		}
	}
	if e.RequireProvisioned {
		isProvisioned, ok := t.provisioned[e.Path]
		switch {
		case !ok:
			return "instance provisioned state is still unknown"
		case !isProvisioned:
			return "instance not provisioned"
		}
	}
	if e.Require != "" {
		satisfied, ok := t.reqSatisfied.Get(e.Path, e.Key)
		switch {
		case !ok:
			return fmt.Sprintf("require %s not yet evaluated", e.Require)
		case satisfied != nil:
			return satisfied.Error()
		}
	}
	return ""
}

// holdReason says why a job due now is held back for a moment, "" when it is
// not.
//
// A job whose eligibility is read from the status of the instance, its
// requirements or its provisioned state, is held while an action of the
// instance runs: the status is in flux then. A provision off the leader
// starts the resources and stops them at once, and a task requiring one of
// them up was started in the instant it was, to run on a node it was not to
// run on.
func (t *T) holdReason(e schedule.Entry) string {
	if e.Path.IsZero() || (e.Require == "" && !e.RequireProvisioned) {
		return ""
	}
	mon := instance.MonitorData.GetByPathAndNode(e.Path, t.localhost)
	if mon == nil || !mon.State.IsDoing() {
		return ""
	}
	return fmt.Sprintf("instance %s", mon.State)
}

// skipReason says why the job due now does not run, "" when it runs.
//
// It is blockReason, and the conditions that only last a while and do not
// unplan the job: the next period runs if they are gone.
func (t *T) skipReason(e schedule.Entry) string {
	if reason := t.blockReason(e); reason != "" {
		return reason
	}
	if e.Path.IsZero() || !e.RequireReplicationSource {
		return ""
	}
	// A sync started while the object is being stopped or switched holds
	// the object lock the stop needs, and may be sending when the peer
	// takes over.
	if mon := instance.MonitorData.GetByPathAndNode(e.Path, t.localhost); mon != nil && mon.GlobalExpect != instance.MonitorGlobalExpectNone && mon.GlobalExpect != instance.MonitorGlobalExpectInit {
		return fmt.Sprintf("orchestration %s in progress", mon.GlobalExpect)
	}
	// A node being drained shuts its instances down without waiting for
	// the syncs, and interrupts the ones running: a sync started meanwhile
	// would be sending while a peer takes over.
	if mon := node.MonitorData.GetByNode(t.localhost); mon != nil && mon.LocalExpect == node.MonitorLocalExpectDrained {
		return "node draining"
	}
	return ""
}

func (t *T) runningCount(e schedule.Entry) (int, error) {
	if e.RunDir == "" {
		return -1, nil
	}
	dir := runfiles.Dir{
		Path: e.RunDir,
		Log:  t.jobLogger(e),
	}
	n, err := dir.Count()
	if err != nil {
		return -1, err
	}
	return n, nil
}

func (t *T) Start(ctx context.Context) error {
	errC := make(chan error)
	t.ctx, t.cancel = context.WithCancel(ctx)

	t.wg.Add(1)
	go func(errC chan<- error) {
		defer t.wg.Done()
		errC <- nil
		t.loop()
	}(errC)

	return <-errC
}

func (t *T) Stop() error {
	t.log.Infof("stopping")
	defer t.log.Infof("stopped")
	t.cancel()
	t.wg.Wait()
	return nil
}

func (t *T) startSubscriptions() *pubsub.Subscription {
	sub := pubsub.SubFromContext(t.ctx, "daemon.scheduler", t.subQS)
	labelLocalhost := pubsub.Label{"node", t.localhost}
	sub.AddFilter(&msgbus.AuditStart{}, labelLocalhost)
	sub.AddFilter(&msgbus.AuditStop{}, labelLocalhost)
	sub.AddFilter(&msgbus.InstanceStatusDeleted{}, labelLocalhost)
	sub.AddFilter(&msgbus.ObjectStatusDeleted{}, labelLocalhost)
	sub.AddFilter(&msgbus.ObjectStatusUpdated{}, labelLocalhost)
	sub.AddFilter(&msgbus.NodeConfigUpdated{}, labelLocalhost)
	// Of every node: a job one instance runs is run by the first node of
	// its scope that is up.
	sub.AddFilter(&msgbus.NodeMonitorUpdated{})
	sub.AddFilter(&msgbus.NodeMonitorDeleted{})
	// Of every node: the speaker says whether the collector answers.
	sub.AddFilter(&msgbus.DaemonCollectorUpdated{})
	sub.AddFilter(&msgbus.ClusterConfigUpdated{}, labelLocalhost)
	sub.AddFilter(&msgbus.NetworkPeersUpdated{}, labelLocalhost)
	sub.AddFilter(&msgbus.FileInstalled{}, labelLocalhost)
	sub.Start()
	return sub
}

func (t *T) loop() {
	t.log.Tracef("loop started")
	t.databus = daemondata.FromContext(t.ctx)
	t.publisher = pubsub.PubFromContext(t.ctx)
	sub := t.startSubscriptions()

	defer func() {
		if err := sub.Stop(); err != nil {
			t.log.Errorf("subscription stop: %s", err)
		}
	}()

	t.timer = time.NewTimer(maxSleep)
	defer t.timer.Stop()

	// The NodeMonitorUpdated event can be fired before our subscription.
	// As this event enables the scheduler, we can't afford missing it.
	// Read the NodeMonitor state from cache.
	if nodeMonitorData := node.MonitorData.GetByNode(t.localhost); nodeMonitorData != nil {
		t.toggleEnabled(nodeMonitorData.State)
	}

	t.status.State = "running"
	t.status.ConfiguredAt = time.Now()
	if nodeConfig := node.ConfigData.GetByNode(hostname.Hostname()); nodeConfig != nil {
		if nodeConfig.MaxParallel > 0 {
			t.maxRunning = nodeConfig.MaxParallel
			t.status.MaxRunning = t.maxRunning
			t.publishUpdate()
		} else {
			t.log.Warnf("ignore node config with MaxParallel value 0")
		}
	}

	// The jobs planned above, at start, are taken when due, not at the
	// first wake of a timer set before they were planned.
	t.armTimer()

	for {
		select {
		case ev := <-sub.C:
			switch c := ev.(type) {
			case *msgbus.AuditStart:
				t.log.HandleAuditStart(c.Q, c.Subsystems, "scheduler")
			case *msgbus.AuditStop:
				t.log.HandleAuditStop(c.Q, c.Subsystems, "scheduler")
			case *msgbus.InstanceStatusDeleted:
				t.onInstanceStatusDeleted(c)
			case *msgbus.NodeMonitorUpdated:
				t.onNodeMonitorUpdated(c)
			case *msgbus.NodeMonitorDeleted:
				t.onNodeMonitorDeleted(c)
			case *msgbus.NodeConfigUpdated:
				t.onNodeConfigUpdated(c)
			case *msgbus.ObjectStatusUpdated:
				t.onObjectStatusUpdated(c)
			case *msgbus.ObjectStatusDeleted:
				t.onObjectStatusDeleted(c)
			case *msgbus.DaemonCollectorUpdated:
				t.onDaemonCollectorUpdated(c)
			case *msgbus.ClusterConfigUpdated:
				t.onClusterConfigUpdated(c)
			case *msgbus.NetworkPeersUpdated:
				t.onNetworkPeersUpdated(c)
			case *msgbus.FileInstalled:
				t.onFileInstalled(c)
			}
		case <-t.timer.C:
			t.onTick()
		case <-t.ctx.Done():
			t.jobs.purge()
			return
		}
		// Whatever was handled may have planned a job sooner than the
		// timer is set to wake, or unplanned the one it waits for.
		t.armTimer()
	}
}

func (t *T) onInstanceStatusDeleted(c *msgbus.InstanceStatusDeleted) {
	t.loggerWithPath(c.Path).Infof("unschedule all jobs (instance deleted)")
	t.unschedule(c.Path)
	// The delete of the instance removed its var dir, and the last_run_on
	// files with it, while the object may live on its peers: the times
	// kept are the ones of files that are no more, and the instance made
	// again has its files written again.
	t.lastRunOnFileAt.UnsetPath(c.Path)
}

func (t *T) onInstanceStatusUpdated(c *msgbus.InstanceStatusUpdated) bool {
	if c.Node == t.localhost {
		return t.onLocalInstanceStatusUpdated(c)
	} else {
		return t.onPeerInstanceStatusUpdated(c)
	}
}

func (t *T) onLocalInstanceStatusUpdated(c *msgbus.InstanceStatusUpdated) bool {
	// The status is kept whether or not the schedules of the object are
	// known yet: at daemon start, the first status comes before them, and
	// scheduleObject evaluates the requirements of the jobs from it.
	t.localStatus[c.Path] = c.Value
	changed := t.updateNotSource(c.Path, c.Value)

	// The runs require the local instance provisioned, not the object: a
	// peer instance not provisioned, as the one of a node joining, blocks
	// none of them here.
	if c.Value.Provisioned == provisioned.Undef {
		if _, ok := t.provisioned[c.Path]; ok {
			delete(t.provisioned, c.Path)
			changed = true
		}
	} else if t.updateProvisioned(c.Path, c.Value.Provisioned) {
		changed = true
	}

	schedules, ok := t.schedules[c.Path]
	if !ok {
		return changed
	}

	t.lastRunOnAllPeers.Set(c.Path, kwoption.ScheduleStatus, c.Value.UpdatedAt)

	for _, e := range schedules {
		if e.Require == "" {
			continue
		}
		if t.updateReqSatisfied(c.Path, e, c.Value) {
			changed = true
		}
	}
	return changed
}

// checkRequire says why the requirement of a job is not met by the instance
// status st, nil when all its conditions are.
func checkRequire(require string, st instance.Status) error {
	for rid, requiredStatusList := range resourcereqs.New(require).Requirements() {
		resourceStatus, ok := st.Resources[rid]
		if !ok {
			return fmt.Errorf("resource %s not found in the instance status data", rid)
		}
		if !requiredStatusList.Has(resourceStatus.Status) {
			return fmt.Errorf("resource %s status is %s, required %s", rid, resourceStatus.Status, requiredStatusList)
		}
	}
	return nil
}

// updateReqSatisfied records whether the requirement of the job e is met by
// the instance status st, and reports whether that changed.
func (t *T) updateReqSatisfied(path naming.Path, e schedule.Entry, st instance.Status) bool {
	log := t.jobLogger(e)
	satisfied := checkRequire(e.Require, st)
	currentlySatisfied, ok := t.reqSatisfied.Get(path, e.Key)
	t.reqSatisfied.Set(path, e.Key, satisfied)
	switch {
	case satisfied != nil && !ok:
		log.Tracef("requirement unsatisfied: %s", satisfied)
	case satisfied != nil && currentlySatisfied == nil:
		log.Tracef("requirement no longer satisfied: %s", satisfied)
	case satisfied == nil && !ok:
		log.Tracef("requirement satisfied: %s", e.Require)
	case satisfied == nil && currentlySatisfied != nil:
		log.Tracef("requirement now satisfied: %s", e.Require)
	default:
		return false
	}
	return true
}

func (t *T) onPeerInstanceStatusUpdated(c *msgbus.InstanceStatusUpdated) bool {
	if _, ok := t.schedules[c.Path]; !ok {
		// we don't have a local instance
		return false
	}
	pathLog := t.loggerWithPath(c.Path)
	for rid, r := range c.Value.Resources {
		log := pathLog.AddPrefix(rid + ": ")
		resourceId, err := resourceid.Parse(rid)
		if err != nil {
			continue
		}
		switch resourceId.DriverGroup() {
		case driver.GroupTask:
		case driver.GroupSync:
		default:
			continue
		}
		if _, ok := t.lastRunOnAllPeers.Get(c.Path, ridScheduleKey(rid)); !ok {
			if tm, nodename, err := t.readLastRunOnFile(c.Path, rid); err == nil {
				log.Infof("initialize last run at %s on %s", tm, nodename)
				t.lastRunOnAllPeers.Set(c.Path, ridScheduleKey(rid), tm)
			}
		}
		i, ok := r.Info["last_run_at"]
		if !ok {
			continue
		}
		var lastRunAtOnPeer time.Time
		switch v := i.(type) {
		case time.Time:
			lastRunAtOnPeer = v
		case string:
			tm, err := time.Parse(time.RFC3339Nano, v)
			if err != nil {
				continue
			}
			lastRunAtOnPeer = tm
		}
		if !ok {
			continue
		}
		if err := t.updateLastRunOnFile(c.Path, rid, c.Node, lastRunAtOnPeer); err != nil {
			log.Warnf("write last run on file: %s", err)
		}

		lastestRunAtOnPeer, ok := t.lastRunOnAllPeers.Get(c.Path, ridScheduleKey(rid))

		if !ok || lastRunAtOnPeer.After(lastestRunAtOnPeer) {
			log.Tracef("last run on peer %s at %s", c.Node, lastRunAtOnPeer)
			t.lastRunOnAllPeers.Set(c.Path, ridScheduleKey(rid), lastRunAtOnPeer)
		}
	}
	return false
}

func (t *T) lastRunOnFile(path naming.Path, rid string) string {
	return filepath.Join(path.VarDir(), rid, "last_run_on")
}

func (t *T) lastRunOnFileModTime(path naming.Path, rid string) (time.Time, error) {
	p := t.lastRunOnFile(path, rid)
	if stat, err := os.Stat(p); err != nil {
		return time.Time{}, err
	} else {
		return stat.ModTime(), nil
	}
}

func (t *T) readLastRunOnFile(path naming.Path, rid string) (time.Time, string, error) {
	tm, err := t.lastRunOnFileModTime(path, rid)
	if err != nil {
		return tm, "", err
	}
	p := t.lastRunOnFile(path, rid)
	b, err := os.ReadFile(p)
	if err != nil {
		return tm, "", err
	}
	nodename := strings.TrimSpace(string(b))
	return tm, nodename, nil
}

// updateLastRunOnFile writes the last_run_on file of the resource rid when
// tm is after the time it says. The time it says is kept: the file is not
// looked at again for a time not after it.
func (t *T) updateLastRunOnFile(path naming.Path, rid, nodename string, tm time.Time) error {
	if known, ok := t.lastRunOnFileAt.Get(path, rid); ok && !tm.After(known) {
		return nil
	}
	lastTm, err := t.lastRunOnFileModTime(path, rid)
	if errors.Is(err, os.ErrNotExist) {
		// The var dir of an instance deleted, as a purge removes it
		// before its peers report their last status, is not created
		// again: only the directory of the resource is.
		if _, err := os.Stat(path.VarDir()); errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err := os.Mkdir(filepath.Dir(t.lastRunOnFile(path, rid)), 0755); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		return t.writeLastRunOnFileAt(path, rid, nodename, tm)
	} else if err != nil {
		return err
	}
	if !lastTm.IsZero() && !tm.After(lastTm) {
		t.lastRunOnFileAt.Set(path, rid, lastTm)
		return nil
	}
	return t.writeLastRunOnFileAt(path, rid, nodename, tm)
}

// writeLastRunOnFileAt writes the last_run_on file, and keeps the time it
// says once written.
func (t *T) writeLastRunOnFileAt(path naming.Path, rid, nodename string, tm time.Time) error {
	if err := t.writeLastRunOnFile(path, rid, nodename, tm); err != nil {
		return err
	}
	t.lastRunOnFileAt.Set(path, rid, tm)
	return nil
}

func (t *T) writeLastRunOnFile(path naming.Path, rid, nodename string, tm time.Time) error {
	p := t.lastRunOnFile(path, rid)
	f, err := os.Create(p)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(f, "%s\n", nodename); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Chtimes(p, tm, tm)
}

func (t *T) onDaemonCollectorUpdated(c *msgbus.DaemonCollectorUpdated) {
	if t.collectors == nil {
		t.collectors = make(map[string]daemonsubsystem.Collector)
	}
	t.collectors[c.Node] = c.Value
	previousIsCollectorJoinable := t.isCollectorJoinable
	joinable, reason := collectorJoinable(t.localhost, t.collectors)
	t.isCollectorJoinable = joinable
	switch {
	case joinable && !previousIsCollectorJoinable:
		t.log.Infof("enable jobs requiring a joinable collector")
		t.scheduleAll()
	case !joinable && previousIsCollectorJoinable:
		t.log.Infof("disable jobs requiring a joinable collector: %s", reason)
		t.scheduleAll()
	default:
		// A node reaching the collector, or no longer, may run the jobs
		// one instance runs, or no longer.
		t.scheduleOneInstance()
	}
}

// collectorJoinable says whether the jobs requiring the collector run, and
// why not: the collector of the node is to be able to speak, and the
// speaker, this node or the one it follows, is not to find the collector
// unreachable. The jobs feeding an unreachable collector each failed the
// same way, logged as errors at each run: they are held until it answers
// again, the next runs sending what they would have, as a stats push
// sending all the stats since the last one pushed.
func collectorJoinable(localhost string, collectors map[string]daemonsubsystem.Collector) (bool, string) {
	local, ok := collectors[localhost]
	if !ok {
		return false, "collector state unknown"
	}
	switch local.State {
	case "speaker", "speaker-candidate":
	default:
		return false, "collector " + local.State
	}
	speaker := localhost
	if local.State != "speaker" && local.Speaker != "" {
		speaker = local.Speaker
	}
	s, ok := collectors[speaker]
	if speaker != localhost && (!ok || s.State == "") {
		// The speaker this node follows says whether the collector
		// answers: the jobs wait for its status, as at the start of
		// the daemon.
		return false, fmt.Sprintf("the collector status of the speaker %s is not known yet", speaker)
	}
	if ok && s.UnreachableSince != nil && s.Url == local.Url {
		return false, fmt.Sprintf("the collector %s is unreachable from %s since %s", s.Url, speaker, s.UnreachableSince.Format(time.RFC3339))
	}
	return true, ""
}

func (t *T) onObjectStatusDeleted(c *msgbus.ObjectStatusDeleted) {
	t.lastRunOnAllPeers.UnsetPath(c.Path)
	t.lastRunOnFileAt.UnsetPath(c.Path)
	t.reqSatisfied.UnsetPath(c.Path)
	delete(t.provisioned, c.Path)
	delete(t.failover, c.Path)
	delete(t.notSource, c.Path)
	delete(t.localStatus, c.Path)
}

func (t *T) onObjectStatusUpdated(c *msgbus.ObjectStatusUpdated) {
	if c.Value.ActorStatus == nil {
		// An object that is no actor has no status the jobs depend on:
		// only its configuration, for the ones it has, as the push of an
		// array object.
		if srcEv, ok := c.SrcEv.(*msgbus.InstanceConfigUpdated); ok && t.onInstanceConfigUpdated(srcEv) {
			t.scheduleObject(c.Path)
		}
		return
	}
	var changed bool
	switch srcEv := c.SrcEv.(type) {
	case *msgbus.InstanceStatusUpdated:
		if t.onInstanceStatusUpdated(srcEv) {
			changed = true
		}
	case *msgbus.InstanceConfigUpdated:
		if t.onInstanceConfigUpdated(srcEv) {
			changed = true
		}
	}
	if t.updateFailover(c.Path, c.Value.Topology) {
		changed = true
	}
	if changed {
		t.scheduleObject(c.Path)
	}
}

func (t *T) updateFailover(path naming.Path, state topology.T) bool {
	wasFailover, ok := t.failover[path]
	isFailover := state == topology.Failover
	t.failover[path] = isFailover
	if !ok || isFailover != wasFailover {
		return true
	}
	return false
}

// updateNotSource records whether the local instance of path is the one its
// data is replicated from, and reports whether that changed.
func (t *T) updateNotSource(path naming.Path, st instance.Status) bool {
	isSource, reason := st.ReplicationSource()
	if isSource {
		reason = ""
	}
	was, ok := t.notSource[path]
	t.notSource[path] = reason
	return !ok || (was == "") != (reason == "")
}

func (t *T) updateProvisioned(path naming.Path, state provisioned.T) bool {
	isProvisioned := state.IsOneOf(provisioned.True, provisioned.NotApplicable)
	wasProvisioned, ok := t.provisioned[path]
	t.provisioned[path] = isProvisioned
	if !ok || isProvisioned != wasProvisioned {
		return true
	}
	return false
}

func (t *T) loggerWithPath(path naming.Path) *plog.Logger {
	return naming.LogWithPath(t.log, path).AddPrefix(fmt.Sprintf("%s: ", path))
}

func (t *T) onInstanceConfigUpdated(c *msgbus.InstanceConfigUpdated) bool {
	if c.Value.ActorConfig == nil && c.Value.Schedules == nil {
		t.loggerWithPath(c.Path).Tracef("ignore config change: no schedules")
		return false
	}
	if c.Node != t.localhost {
		t.loggerWithPath(c.Path).Tracef("ignore config change: config update event is from a peer")
		return false
	}
	if !t.enabled {
		t.loggerWithPath(c.Path).Tracef("ignore config change: scheduler is disabled")
		return false
	}
	t.loggerWithPath(c.Path).Tracef("update schedules on config change")
	return true
}

func (t *T) onNodeConfigUpdated(c *msgbus.NodeConfigUpdated) {
	if c.Value.MaxParallel > 0 {
		t.maxRunning = c.Value.MaxParallel

		if t.status.MaxRunning != t.maxRunning {
			t.log.Infof("max running changed %d -> %d", t.status.MaxRunning, t.maxRunning)
			t.status.MaxRunning = t.maxRunning
			t.publishUpdate()
		}
	} else {
		t.log.Warnf("on NodeConfigUpdated ignore MaxParallel value 0")
	}
	switch {
	case t.enabled:
		t.log.Tracef("node: update schedules on config change")
		t.scheduleNode()
	}
}

func (t *T) onNodeMonitorUpdated(c *msgbus.NodeMonitorUpdated) {
	if c.Node != t.localhost {
		// A peer changing state may run the jobs one instance runs,
		// or no longer.
		t.scheduleOneInstance()
		return
	}
	t.toggleEnabled(c.Value.State)
}

func (t *T) onNodeMonitorDeleted(c *msgbus.NodeMonitorDeleted) {
	if c.Node != t.localhost {
		t.scheduleOneInstance()
	}
}

// oneInstanceNode returns the node running the job of e, a job one instance
// of the object runs: the first node of the scope of the object, in the
// order its nodes keyword says, whose node monitor says its scheduler runs,
// and reaching the collector when the job requires it. It is "" when no node
// is. Every node finds the same one from the cluster data, which a node
// seeing it differently for a moment, as in a split, has two nodes run the
// job then, once each.
func (t *T) oneInstanceNode(e schedule.Entry) string {
	cfg := instance.ConfigData.GetByPathAndNode(e.Path, t.localhost)
	if cfg == nil {
		return ""
	}
	for _, n := range cfg.Scope {
		mon := node.MonitorData.GetByNode(n)
		if mon == nil || !t.isNodeStateCompatible(mon.State) || isNodeStateStopping(mon.State) {
			continue
		}
		if e.RequireCollector {
			if ok, _ := collectorJoinable(n, t.collectors); !ok {
				continue
			}
		}
		return n
	}
	return ""
}

// scheduleOneInstance plans again the jobs one instance of their object
// runs, the node running them depending on the state of the others.
func (t *T) scheduleOneInstance() {
	if !t.enabled {
		return
	}
	for path, entries := range t.schedules {
		for _, e := range entries {
			if e.OneInstance {
				t.scheduleObject(path)
				break
			}
		}
	}
}

// isNodeStateStopping tells a peer whose daemon is stopping, its shutdown
// done, or in a state this agent does not know: it runs a job no more, but
// its scheduler is not disabled by the state, as the scheduler of a node
// whose shutdown failed runs on, and so the node runs the jobs one instance
// runs, being up.
func isNodeStateStopping(state node.MonitorState) bool {
	return state == node.MonitorStateShutdownSuccess || state == node.MonitorStateUnknown
}

func (t *T) isNodeStateCompatible(state node.MonitorState) bool {
	_, ok := incompatibleNodeMonitorStatus[state]
	return !ok
}

func (t *T) toggleEnabled(state node.MonitorState) {
	isNodeStateCompatible := t.isNodeStateCompatible(state)
	switch {
	case !isNodeStateCompatible && t.enabled:
		t.log.Infof("disable scheduling (node monitor status is now %s)", state)
		t.jobs.purge()
		t.triggers = make(triggerMap)
		t.enabled = false
	case isNodeStateCompatible && !t.enabled:
		t.log.Infof("enable scheduling (node monitor status is now %s)", state)
		t.enabled = true
		t.scheduleAll()
	}
}

func (t *T) scheduleAll() {
	for p := range instance.StatusData.GetByNode(t.localhost) {
		t.scheduleObject(p)
	}
	t.scheduleNode()
}

func (t *T) scheduleNode() {
	if !t.enabled {
		return
	}
	nodeConfig := node.ConfigData.GetByNode(t.localhost)
	if nodeConfig == nil {
		return
	}
	t.scheduleEntries(naming.Path{}, nodeConfig.Schedules)
}

func (t *T) scheduleObject(path naming.Path) {
	if !t.enabled {
		return
	}
	instanceConfig := instance.ConfigData.GetByPathAndNode(path, t.localhost)
	if instanceConfig == nil || (instanceConfig.ActorConfig == nil && instanceConfig.Schedules == nil) {
		// only actor objects and array objects have scheduled actions
		return
	}
	t.scheduleEntries(path, instanceConfig.Schedules)
}

// scheduleEntries plans the jobs of the schedules of the node or an object,
// the ones not planned yet and the ones whose schedule changed, and unplans
// the ones that can no longer run and the ones no longer configured.
func (t *T) scheduleEntries(path naming.Path, configs []schedule.Config) {
	now := t.now()
	seen := make(map[string]bool, len(configs))
	for _, config := range configs {
		e := schedule.Entry{
			Node:   t.localhost,
			Path:   path,
			Config: config,
		}
		seen[e.Key] = true
		prev, hadSchedule := t.schedules.Get(path, e.Key)
		// The last run of an entry the events run is kept, or read from
		// its last run file after a daemon start, as the job of a
		// scheduled entry keeps it: the listings show it.
		if hadSchedule {
			e.LastRunAt = prev.LastRunAt
		} else if len(e.On) > 0 {
			e.LastRunAt = e.GetLastRun()
		}
		t.schedules.Add(path, e)
		j, hasJob := t.jobs.get(path, e.Key)
		logger := t.jobLogger(e)
		unschedule := func(reason string) {
			if hasJob {
				logger.Infof("unschedule (%s)", reason)
				t.jobs.del(path, e.Key)
			}
		}

		// The requirements not evaluated yet are evaluated from the last
		// status of the instance, when one came before the schedules: the
		// runs the on events ask for require them too, scheduled or not.
		if st, ok := t.localStatus[path]; ok && !path.IsZero() {
			if _, ok := t.notSource[path]; !ok && e.RequireReplicationSource {
				t.updateNotSource(path, st)
			}
			if _, ok := t.reqSatisfied.Get(path, e.Key); !ok && e.Require != "" {
				t.updateReqSatisfied(path, e, st)
			}
		}

		if e.Schedule == "" || e.Schedule == "@0" {
			unschedule("schedule is @0")
			continue
		}
		if reason := t.blockReason(e); reason != "" {
			unschedule(reason)
			// The listings say why the job has no next run.
			e.Reason = reason
			t.schedules.Add(path, e)
			continue
		}

		switch {
		case !hasJob:
			t.planJob(e, now)
			if j, ok := t.jobs.get(path, e.Key); ok {
				logger.Infof("schedule (next at %s)", j.entry.NextRunAt.Format(time.RFC3339))
			}
		case hadSchedule && prev.Schedule != e.Schedule:
			// The job keeps its last run: the new schedule counts from it.
			e.LastRunAt = j.entry.LastRunAt
			t.planJob(e, now)
			if j, ok := t.jobs.get(path, e.Key); ok {
				logger.Infof("reschedule (schedule changed from %s, next at %s)", prev.Schedule, j.entry.NextRunAt.Format(time.RFC3339))
			}
		}
	}

	// Unplan the jobs, and forget the schedules, no longer configured.
	for _, key := range t.jobs.keys(path) {
		if !seen[key] {
			j, _ := t.jobs.get(path, key)
			t.jobLogger(j.entry).Infof("unschedule (no longer configured)")
			t.jobs.del(path, key)
		}
	}
	for key := range t.schedules[path] {
		if !seen[key] {
			t.schedules.Del(path, key)
		}
	}
	// A trigger of an entry gone, or whose pace or events changed, goes
	// with the run it held due: that run was for events the entry no longer
	// runs on.
	for key, g := range t.triggers[path] {
		if e, ok := t.schedules.Get(path, key); !ok || len(e.On) == 0 || !g.isFor(e) {
			t.triggers.Unset(path, key)
		}
	}

	t.updateExposedSchedules(path)
}

func (t *T) updateExposedSchedules(path naming.Path) {
	table := t.schedules.Table(path)
	if table == nil {
		return
	}
	table = table.Merge(t.jobs.table(path))
	schedule.TableData.Set(path, &table)
}

func (t *T) unschedule(path naming.Path) {
	t.reqSatisfied.UnsetPath(path)
	delete(t.notSource, path)
	delete(t.localStatus, path)
	t.schedules.DelPath(path)
	t.jobs.delPath(path)
	t.triggers.UnsetPath(path)
	schedule.TableData.Unset(path)
}

func (t *T) publishUpdate() {
	t.status.UpdatedAt = time.Now()
	daemonsubsystem.DataScheduler.Set(t.localhost, t.status.DeepCopy())
	t.publisher.Pub(&msgbus.DaemonSchedulerUpdated{Node: t.localhost, Value: *t.status.DeepCopy()}, pubsub.Label{"node", t.localhost})
}

func (t pathKeyMap[V]) Get(path naming.Path, key string) (V, bool) {
	v, ok := t[path][key]
	return v, ok
}

func (t pathKeyMap[V]) Set(path naming.Path, key string, v V) {
	m, ok := t[path]
	if !ok {
		m = make(map[string]V)
		t[path] = m
	}
	m[key] = v
}

func (t pathKeyMap[V]) Unset(path naming.Path, key string) {
	delete(t[path], key)
	if len(t[path]) == 0 {
		delete(t, path)
	}
}

func (t pathKeyMap[V]) UnsetPath(path naming.Path) {
	delete(t, path)
}

// ridScheduleKey is the key of the last run of the schedule of a resource.
func ridScheduleKey(rid string) string {
	return rid + ".schedule"
}

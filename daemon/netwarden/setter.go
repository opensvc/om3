package netwarden

import (
	"context"
	"os"
	"sync"

	"github.com/opensvc/om3/v3/core/netrule"
)

type (
	// setJob is a filter to set under a running resource, off the loop of
	// the component: systemd may take minutes to answer, and the loop
	// takes the messages of the bus meanwhile.
	setJob struct {
		// e is the entry of the resource, and file its record.
		e    *entry
		file string

		// next is the record the filter is set from: the one
		// resolved, or the one in force for a lift.
		next netrule.Record

		// backend applies the filter, resolved by the loop.
		backend backend

		// lift sets no filter, and forgets the resource once set, see
		// lift.
		lift bool

		// changed says the filter is not the one recorded, see refresh.
		changed bool

		// err is what the set returned.
		err error
	}

	// setQueue is the filters waiting for the setter. It grows as needed:
	// the loop never waits for the setter, and it holds one filter of each
	// resource at most, see setting.
	setQueue struct {
		mu   sync.Mutex
		l    []*setJob
		wake chan struct{}
	}
)

func newSetQueue() *setQueue {
	return &setQueue{wake: make(chan struct{}, 1)}
}

func (q *setQueue) push(job *setJob) {
	q.mu.Lock()
	q.l = append(q.l, job)
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

func (q *setQueue) pop() (*setJob, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.l) == 0 {
		return nil, false
	}
	job := q.l[0]
	q.l[0] = nil
	q.l = q.l[1:]
	return job, true
}

// setter sets the filters the loop asks, one at a time and in order, until
// the component stops, which ends the set in progress.
func (t *Manager) setter() {
	for {
		job, ok := t.jobs.pop()
		if !ok {
			select {
			case <-t.ctx.Done():
				return
			case <-t.jobs.wake:
			}
			continue
		}
		job.err = t.apply(job)
		select {
		case <-t.ctx.Done():
			return
		case t.done <- job:
		}
	}
}

// apply sets the filter of a job on its backend.
func (t *Manager) apply(job *setJob) error {
	ctx := t.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	filter := job.next.Filter
	if job.lift {
		filter = netrule.Filter{}
	}
	return job.backend.Set(ctx, filter)
}

// set has the filter of a job set, and says it was set and recorded. Off the
// loop once the component is started: the loop goes on taking the messages
// of the bus, and setDone follows the result, when the setter is done. In
// the loop itself before, as in the tests.
func (t *Manager) set(job *setJob) bool {
	job.backend = backendOf(job.next)
	if t.jobs == nil {
		job.err = t.apply(job)
		return t.setDone(job)
	}
	t.setting[job.file] = job
	t.jobs.push(job)
	return false
}

// isSetting says a filter of the resource of a record is being set: what
// would set another waits for it, see again and reread.
func (t *Manager) isSetting(file string) bool {
	_, ok := t.setting[file]
	return ok
}

// isLifting says the filter of the resource of a record is being lifted, its
// configuration having no rule any more, see lift.
func (t *Manager) isLifting(file string) bool {
	job, ok := t.setting[file]
	return ok && job.lift
}

// setDone follows the result of a set, says the filter was set and
// recorded, and then does what was asked of the resource while it was
// being set: resolve its rules again, or read its configuration again.
func (t *Manager) setDone(job *setJob) bool {
	delete(t.setting, job.file)
	var ok bool
	if job.lift {
		ok = t.lifted(job)
	} else {
		ok = t.refreshed(job)
	}
	if t.reread[job.e.path] {
		delete(t.reread, job.e.path)
		t.converge(job.e.path)
	}
	if t.again[job.file] && !t.isSetting(job.file) {
		// Not set by the configuration read again: its rules are
		// the ones of the entry.
		delete(t.again, job.file)
		if e, found := t.entries[job.file]; found {
			t.refresh(e)
		}
	}
	return ok
}

// refreshed follows the set of a filter resolved by refresh: the record
// written with it, or the entry marked to set it again.
func (t *Manager) refreshed(job *setJob) bool {
	e, next, changed := job.e, job.next, job.changed
	if t.superseded(job) {
		// Stopped meanwhile: the stop removed its record.
		t.log.Debugf("%s %s: stopped while its filter was being set: %s is not recorded", e.path, e.rid, next.Filter.Describe())
		return false
	}
	if err := job.err; err != nil {
		t.log.Errorf("%s %s: set the filter of %s: %s", e.path, e.rid, where(next), err)
		// Set again by the next resolution, whatever it resolves to:
		// the one of the filter recorded, not set again were it only
		// to change, may not be the one the slice holds.
		switch {
		case e.prev != nil:
			// The rules changed keep their former ones, whose
			// filter the slice may not hold either.
			e.prev.retry = true
			t.entries[job.file] = e.prev
		case e.unrecorded:
			// Adopted, and not set: forgotten, to be adopted
			// again by the next read of its configuration.
			delete(t.entries, job.file)
		default:
			e.retry = true
		}
		return false
	}
	if e.unrecorded && !job.backend.HasMembers() {
		// Adopted, and stopped while its filter was being set: its
		// stop had no record to remove, and none is written for what
		// no longer runs. The filter the slice may hold is the
		// business of its next start, as the one of a resource with
		// a record stopped while its filter was being set.
		t.log.Debugf("%s %s: stopped while its filter was being set, nothing runs in %s: %s is not recorded", e.path, e.rid, where(next), next.Filter.Describe())
		delete(t.entries, job.file)
		return false
	}
	e.prev = nil
	if !next.Held.Equal(e.rec.Held) || !next.Kept.Equal(e.rec.Kept) {
		t.log.Debugf("%s %s: %s, was %s", e.path, e.rid, memory(next), memory(e.rec))
	}
	switch {
	case e.rules && changed:
		t.log.Infof("%s %s: rules changed: %s on %s, was %s", e.path, e.rid, next.Filter.Describe(), where(next), e.rec.Filter.Describe())
	case e.rules && e.retry:
		t.log.Infof("%s %s: rules changed: %s on %s, as it was, set again, the last set failed", e.path, e.rid, next.Filter.Describe(), where(next))
	case e.rules:
		t.log.Infof("%s %s: rules changed: %s on %s, as it was, set again as the daemon starts", e.path, e.rid, next.Filter.Describe(), where(next))
	case changed:
		t.log.Infof("%s %s: %s on %s, was %s", e.path, e.rid, next.Filter.Describe(), where(next), e.rec.Filter.Describe())
	case e.retry:
		t.log.Infof("%s %s: %s on %s, set again, the last set failed", e.path, e.rid, next.Filter.Describe(), where(next))
	default:
		t.log.Infof("%s %s: %s on %s, set again as the daemon starts", e.path, e.rid, next.Filter.Describe(), where(next))
	}
	e.reapply, e.retry = false, false
	return t.save(e, next)
}

// superseded says the resource of a job stopped while its filter was being
// set: its entry is gone with its record, or is the one of a start since,
// whose record is not the one of the job.
//
// The filter of that start was set on the same slice, before or after the
// one of the job, which nothing tells: it is set again, whatever it resolves
// to.
func (t *Manager) superseded(job *setJob) bool {
	cur, found := t.entries[job.file]
	if found && cur == job.e {
		return false
	}
	if found {
		cur.reapply = true
		t.again[job.file] = true
	}
	return true
}

// lifted follows the lift of the filter of a resource whose configuration
// has no rule any more: forgotten, as its stop would.
func (t *Manager) lifted(job *setJob) bool {
	e := job.e
	if t.superseded(job) {
		// Stopped meanwhile: the stop lifted its filter, and removed
		// its record.
		t.log.Debugf("%s %s: stopped while its filter was being lifted", e.path, e.rid)
		return false
	}
	if err := job.err; err != nil {
		t.log.Errorf("%s %s: lift the filter of %s: %s", e.path, e.rid, where(e.rec), err)
		return false
	}
	t.forget(e)
	return true
}

// forget removes the record of a resource whose configuration has no rule
// any more, its filter lifted.
func (t *Manager) forget(e *entry) {
	if err := os.Remove(e.file); err != nil && !os.IsNotExist(err) {
		t.log.Warnf("%s %s: %s", e.path, e.rid, err)
	}
	delete(t.entries, e.file)
	t.log.Infof("%s %s: rules removed: no filter on %s, was %s", e.path, e.rid, where(e.rec), e.rec.Filter.Describe())
	t.outdate(e)
}

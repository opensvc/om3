// Package session remembers the actions the daemon ran, so a client that
// submitted one can ask how it ended.
//
// A client submitting an action is handed a session id, and an orchestrated
// action an orchestration id, which several sessions run under. Neither is
// answerable from the process table: that one is keyed by pid, holds only
// what is running, and exists to be signaled. This one is keyed by the ids
// the client was given, and outlives the process.
//
// What it holds is bounded, and the bound is the point: a session nobody
// asked about is forgotten rather than kept forever. A client asking for one
// that has been forgotten is told so, which is not the same answer as never
// having heard of it, so a poller can tell "not finished" from "I no longer
// know".
package session

import (
	"context"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/resourceid"
	"github.com/opensvc/om3/v3/util/xsession"
)

type (
	// State is where a session got to.
	State string

	// Exec is one command the daemon ran, or is running.
	//
	// The exec is the unit, not the session: one command reaches several
	// objects of a node under one session id, each of them its own exec with
	// its own outcome and its own duration. So the exec id is what a record
	// is keyed by, and the session id is what several of them share.
	Exec struct {
		SessionID       string     `json:"session_id"`
		ExecID          string     `json:"exec_id"`
		OrchestrationID string     `json:"orchestration_id,omitempty"`
		Node            string     `json:"node"`
		Path            string     `json:"path,omitempty"`
		Origin          string     `json:"origin"`
		RID             string     `json:"rid,omitempty"`
		Title           string     `json:"title,omitempty"`
		Command         string     `json:"command"`
		State           State      `json:"state"`
		Error           string     `json:"error,omitempty"`
		ExitCode        *int       `json:"exit_code,omitempty"`
		StartedAt       time.Time  `json:"started_at"`
		EndedAt         *time.Time `json:"ended_at,omitempty"`
	}

	// Orchestration is one orchestration the daemon accepted, and the
	// execs it ran under it.
	Orchestration struct {
		OrchestrationID string `json:"orchestration_id"`
		Node            string `json:"node"`
		Path            string `json:"path,omitempty"`
		// Expect is the state the orchestration is for. An object is asked
		// by a global expect; a node by a global one to freeze and a local
		// one to drain.
		Expect    string     `json:"expect,omitempty"`
		State     State      `json:"state"`
		Error     string     `json:"error,omitempty"`
		StartedAt time.Time  `json:"started_at"`
		EndedAt   *time.Time `json:"ended_at,omitempty"`
	}
)

const (
	// StateRunning is a session the daemon has not seen the end of.
	StateRunning State = "running"

	// StateSucceeded is a session that ended without an error.
	StateSucceeded State = "succeeded"

	// StateFailed is a session that ended with one.
	StateFailed State = "failed"

	// StateAborted is an orchestration that was asked to stop before
	// reaching what it was for.
	StateAborted State = "aborted"

	// StateRefused is an orchestration the monitor would not accept.
	StateRefused State = "refused"
)

var (
	mu sync.RWMutex

	execs          = make(map[string]*Exec)
	orchestrations = make(map[string]*Orchestration)

	// participants is, per orchestration, the nodes whose instance monitor
	// carries its id. An orchestration is over when the last one drops it.
	participants = make(map[string]map[string]bool)

	// monitorOrchestration is the orchestration each instance monitor last
	// carried, so the one a node drops is known when its monitor stops
	// naming one.
	monitorOrchestration = make(map[string]string)

	// leftOnDeletion is the orchestration each instance monitor dropped the
	// id of a delete or purge with, the node leaving it only once the
	// monitor is deleted: the instance is gone then.
	leftOnDeletion = make(map[string]string)

	// failures is, per orchestration, what its participants left it on when
	// they left it on a failure.
	//
	// The node that accepted an orchestration publishes how it ended, and is
	// the only one to hear its own publication. Every other node has the
	// monitors, and the state a node drops the orchestration id with is what
	// they say: an instance that gave up keeps the state it failed on, so a
	// node that never accepted anything answers for the outcome too.
	failures = make(map[string][]string)

	// endedC is closed and replaced whenever something ends, waking the
	// waiters, which then look at what they are waiting for. One channel for
	// all of them costs a wake-up per end rather than a registry keyed by id,
	// and the ends of a cluster are rare enough for that to be the cheaper
	// of the two.
	endedC = make(chan struct{})

	// MaxEntries is how many ended entries of each kind are kept. A running
	// one is never dropped for the count: what is running is bounded by what
	// the node can run at once, and dropping it would lose the answer a
	// client is waiting for.
	MaxEntries = 1000

	// MaxAge is how long an ended entry is kept.
	MaxAge = time.Hour
)

// notifyEnded wakes the waiters. The caller holds the write lock.
func notifyEnded() {
	close(endedC)
	endedC = make(chan struct{})
}

// ended returns the channel closed by the next end.
//
// A waiter takes it before reading what it waits for, so an end landing
// between the read and the wait closes a channel it already holds, rather
// than one it has not taken yet.
func ended() <-chan struct{} {
	mu.RLock()
	defer mu.RUnlock()
	return endedC
}

// WaitOrchestration waits for the orchestration of an id to end.
//
// It returns the orchestration and whether it is known, so a caller can tell
// an orchestration still running when it gave up waiting from one this node
// never heard of or has forgotten.
func WaitOrchestration(ctx context.Context, id string) (Orchestration, bool) {
	for {
		c := ended()
		o, ok := GetOrchestration(id)
		if !ok {
			// The api records an orchestration before handing its id
			// out, and the monitors of the other nodes tell theirs, so
			// an id not known is one dropped, or that never ran here:
			// waiting would not make it known.
			return o, false
		}
		if o.EndedAt != nil {
			return o, true
		}
		select {
		case <-ctx.Done():
			return GetOrchestration(id)
		case <-c:
		}
	}
}

// WaitExec waits for the exec of an id to end, and returns it and whether it
// is known. An exec not known is answered at once: the daemon records an exec
// before handing its id to the client that submitted it, so an id it does not
// know is one it dropped, or one that never ran on this node, and waiting
// would not make it known.
func WaitExec(ctx context.Context, id string) (Exec, bool) {
	for {
		c := ended()
		e, ok := GetExec(id)
		if !ok {
			return e, false
		}
		if e.EndedAt != nil {
			return e, true
		}
		select {
		case <-ctx.Done():
			return GetExec(id)
		case <-c:
		}
	}
}

// WaitExecs waits for the execs a filter selects to be done, and returns
// them, with whether any was still running when it gave up.
//
// A session is not a record of its own: it is the id several execs share, one
// per object the submitted command reached on this node, so waiting for a
// session is waiting for this filter to select nothing running. A node that
// ran nothing for the filter answers at once with nothing, rather than
// holding the request: what the filter names may have run entirely
// elsewhere, and only the client gathering the nodes can tell.
func WaitExecs(ctx context.Context, f Filter) ([]Exec, bool) {
	isRunning := func(l []Exec) bool {
		for _, e := range l {
			if e.EndedAt == nil {
				return true
			}
		}
		return false
	}
	for {
		c := ended()
		l := ListExecs(f)
		if !isRunning(l) {
			return l, false
		}
		select {
		case <-ctx.Done():
			l := ListExecs(f)
			return l, isRunning(l)
		case <-c:
		}
	}
}

// AddExec records an exec the daemon started.
func AddExec(s Exec) {
	if s.ExecID == "" {
		return
	}
	mu.Lock()
	defer mu.Unlock()
	if s.StartedAt.IsZero() {
		s.StartedAt = time.Now()
	}
	s.State = StateRunning
	execs[s.ExecID] = &s
}

// EndExec records how an exec ended.
//
// It ends the exec and not the session: several execs share a session id, and
// ending by that id would have the second of them overwrite the first, which
// is how a command reaching two objects of a node reported one outcome.
//
// An exec the daemon never saw start is recorded all the same: the end
// carries what is needed to answer, and losing it because a message was
// missed would leave a client polling something that is over.
func EndExec(execID, sessionID string, state State, errS string, exitCode int, duration time.Duration) {
	if execID == "" {
		return
	}
	mu.Lock()
	defer mu.Unlock()
	now := time.Now()
	s, ok := execs[execID]
	if !ok {
		s = &Exec{SessionID: sessionID, ExecID: execID, StartedAt: now.Add(-duration)}
		execs[execID] = s
	}
	s.State = state
	s.Error = errS
	s.ExitCode = &exitCode
	// The end is the start plus what the publisher measured, not the instant
	// this was told about it. Stamping arrival time would put the bus latency
	// between the two ends, so that ended_at - started_at disagreed with the
	// duration by an amount nothing bounds.
	endedAt := s.StartedAt.Add(duration)
	s.EndedAt = &endedAt
	notifyEnded()
	purgeExecs()
}

// AddOrchestration records an orchestration the monitor accepted.
func AddOrchestration(o Orchestration) {
	if o.OrchestrationID == "" {
		return
	}
	mu.Lock()
	defer mu.Unlock()
	if o.StartedAt.IsZero() {
		o.StartedAt = time.Now()
	}
	o.State = StateRunning
	orchestrations[o.OrchestrationID] = &o
}

// AddOrchestrationIfUnknown records an orchestration the store does not know
// yet, as the api does for the id it hands out, before the monitor taking it
// on says so: a client asking about the id at once then finds it. An
// orchestration already known is left alone, as the monitor may have said by
// then how it ended.
func AddOrchestrationIfUnknown(o Orchestration) {
	if o.OrchestrationID == "" {
		return
	}
	mu.Lock()
	defer mu.Unlock()
	if _, ok := orchestrations[o.OrchestrationID]; ok {
		return
	}
	if o.StartedAt.IsZero() {
		o.StartedAt = time.Now()
	}
	o.State = StateRunning
	orchestrations[o.OrchestrationID] = &o
}

// EndOrchestration records how an orchestration ended.
func EndOrchestration(id string, state State, errS string) {
	if id == "" {
		return
	}
	mu.Lock()
	defer mu.Unlock()
	now := time.Now()
	o, ok := orchestrations[id]
	if !ok {
		o = &Orchestration{OrchestrationID: id, StartedAt: now}
		orchestrations[id] = o
	}
	if ok && o.EndedAt == nil && state == StateSucceeded && endsWithDeletion(id) {
		// The node that accepted a delete or a purge says it ended as
		// its own instance goes: the orchestration is over once its
		// participants left and the object is gone, as on the other
		// nodes, rather than when this one is done.
		if len(participants[id]) > 0 {
			return
		}
		if len(failures[id]) == 0 && !endIfGone(id, o, now) {
			return
		}
		delete(awaitingGone, id)
		finish(id, o, now)
		return
	}
	o.State = state
	o.Error = errS
	o.EndedAt = &now
	delete(failures, id)
	delete(awaitingGone, id)
	notifyEnded()
	purgeOrchestrations()
}

// NoteMonitor records what the instance monitor of a node says about the
// orchestration of an object.
//
// Every node holds the monitor of every node, the daemon replicating them for
// the orchestration to converge at all, so this is what lets any node answer
// for an orchestration accepted by another. The alternative was for the node
// that accepted one to be named to the client, and for the client to be able
// to ask that node, which a client reaching the cluster through a floating
// address cannot: the address moves, and a switch is what moves it.
//
// id is empty when the monitor names no orchestration, which is how the end
// of one is seen: the id is unset on a node when the orchestration is reached
// there, so the last node to drop it ends it.
//
// A node reaches a delete or a purge before its instance monitor is deleted,
// and drops the id then: it leaves the orchestration once its monitor is
// deleted, which NoteMonitorDeleted says, for a client told the
// orchestration is over to find no trace of the object, as a create of the
// same name that the daemon refuses while it still knows an instance. A node
// dropping the id on a failure leaves it at once, its instance staying.
func NoteMonitor(path, node, id, expect, failure string, updatedAt time.Time) {
	mu.Lock()
	defer mu.Unlock()

	key := path + "/" + node
	if pending, ok := leftOnDeletion[key]; ok && id != "" {
		// The instance lives on, under a new orchestration.
		delete(leftOnDeletion, key)
		leave(pending, node, "")
	}
	previous := monitorOrchestration[key]
	if previous == id {
		return
	}
	if previous != "" && id == "" && failure == "" && endsWithDeletion(previous) {
		delete(monitorOrchestration, key)
		leftOnDeletion[key] = previous
		return
	}
	if previous != "" {
		leave(previous, node, failure)
	}
	if id == "" {
		delete(monitorOrchestration, key)
		return
	}
	monitorOrchestration[key] = id
	join(id, path, node, expect, updatedAt)
}

// NoteMonitorDeleted records that the instance monitor of a node is deleted,
// which takes the node out of the orchestration its monitor carried, or the
// delete or purge it dropped the id of.
func NoteMonitorDeleted(path, node string) {
	mu.Lock()
	defer mu.Unlock()
	key := path + "/" + node
	if pending, ok := leftOnDeletion[key]; ok {
		delete(leftOnDeletion, key)
		leave(pending, node, "")
	}
	if previous, ok := monitorOrchestration[key]; ok {
		delete(monitorOrchestration, key)
		leave(previous, node, "")
	}
}

// endsWithDeletion says the orchestration of id deletes the instances, its
// participants leaving it when their monitor is deleted. The caller holds the
// lock.
func endsWithDeletion(id string) bool {
	o, ok := orchestrations[id]
	if !ok {
		return false
	}
	switch o.Expect {
	case instance.MonitorGlobalExpectDeleted.String(), instance.MonitorGlobalExpectPurged.String():
		return true
	default:
		return false
	}
}

// runsNoAction says the orchestration of id is an abort of an object, which
// runs no action on the instances: the failure a node drops its id with is
// the one of the orchestration it aborted, or of one that ended before it,
// which an abort with nothing to abort leaves in place. Counted, it ended the
// abort failed here as the monitor dropped the id, before the node that
// accepted the abort announced its end, which does not count it: the
// requester waiting for the abort was answered failed (qatests 308.02.1).
//
// An abort of the nodes, which has no path, is not one: the node monitor
// ends it failed on the failure state a node drops its id with, as a drain
// failing as it is aborted, and the nodes that did not accept it, which get
// no end, have only that state to say the same. The caller holds the lock.
func runsNoAction(id string) bool {
	o, ok := orchestrations[id]
	return ok && o.Path != "" && o.Expect == instance.MonitorGlobalExpectAborted.String()
}

// join adds a node to an orchestration, and records the orchestration when it
// is the first node to name it. The caller holds the lock.
func join(id, path, node, expect string, updatedAt time.Time) {
	if participants[id] == nil {
		participants[id] = make(map[string]bool)
	}
	participants[id][node] = true

	o, ok := orchestrations[id]
	if !ok {
		startedAt := updatedAt
		if startedAt.IsZero() {
			startedAt = time.Now()
		}
		orchestrations[id] = &Orchestration{
			OrchestrationID: id,
			// Node is the node that accepted the orchestration, which only
			// the acceptance says. A monitor naming the id says the node is
			// in the orchestration, not that it accepted it, and every node
			// of the object names it.
			Path:      path,
			Expect:    expect,
			State:     StateRunning,
			StartedAt: startedAt,
		}
		return
	}
	// What an orchestration is for is the same on every node, so a node
	// joining late is as good a source for it as the first one.
	if o.Expect == "" {
		o.Expect = expect
	}
	if o.Path == "" {
		o.Path = path
	}
}

// leave drops a node from an orchestration, and ends the orchestration when
// it was the last. The caller holds the lock.
func leave(id, node, failure string) {
	if failure != "" && !runsNoAction(id) {
		failures[id] = append(failures[id], failure)
	}
	if participants[id] != nil {
		delete(participants[id], node)
		if len(participants[id]) > 0 {
			return
		}
		delete(participants, id)
	}
	o, ok := orchestrations[id]
	if !ok {
		return
	}
	if o.EndedAt != nil {
		// Ended already, and by something that knows how it ended: an
		// orchestration that was aborted or refused says so, where the
		// monitors falling silent only says it is over.
		return
	}
	now := time.Now()
	if endsWithDeletion(id) && len(failures[id]) == 0 && !endIfGone(id, o, now) {
		// The object is to be gone too, its instances on nodes not
		// seen running the orchestration yet with it.
		return
	}
	finish(id, o, now)
}

// finish ends the orchestration of id, failed when a participant said so.
// The caller holds the lock.
func finish(id string, o *Orchestration, now time.Time) {
	if l := failures[id]; len(l) > 0 {
		o.State = StateFailed
		o.Error = strings.Join(l, ", ")
	} else {
		o.State = StateSucceeded
	}
	o.EndedAt = &now
	delete(failures, id)
	notifyEnded()
	purgeOrchestrations()
}

// GetExec returns the exec of an id, and whether it is still known.
func GetExec(execID string) (Exec, bool) {
	mu.RLock()
	defer mu.RUnlock()
	s, ok := execs[execID]
	if !ok {
		return Exec{}, false
	}
	return *s, true
}

// GetOrchestration returns the orchestration of an id, and whether it is
// still known.
func GetOrchestration(id string) (Orchestration, bool) {
	mu.RLock()
	defer mu.RUnlock()
	o, ok := orchestrations[id]
	if !ok {
		return Orchestration{}, false
	}
	return *o, true
}

// Filter is what a listing is narrowed by. A zero value narrows nothing.
type Filter struct {
	States          []State
	Origins         []string
	SessionID       string
	OrchestrationID string
	ExecID          string

	// Path is the object selector, comma-separated path patterns
	// matched against the path of each record, see naming.MatchPatterns.
	Path string

	Node string
	RID  string

	// Readable, when set, says the path of a record is one the caller may
	// read: the records it refuses are not listed, and not waited for.
	Readable func(path string) bool
}

func (f Filter) match(s *Exec) bool {
	if f.Readable != nil && !f.Readable(s.Path) {
		return false
	}
	if f.ExecID != "" && s.ExecID != f.ExecID {
		return false
	}
	if f.SessionID != "" && s.SessionID != f.SessionID {
		return false
	}
	if f.OrchestrationID != "" && s.OrchestrationID != f.OrchestrationID {
		return false
	}
	if !naming.MatchPatterns(f.Path, s.Path) {
		return false
	}
	if f.Node != "" && s.Node != f.Node {
		return false
	}
	if f.RID != "" && !resourceid.Match(s.RID, f.RID) {
		return false
	}
	if len(f.Origins) > 0 && !slices.Contains(f.Origins, s.Origin) {
		return false
	}
	if len(f.States) == 0 {
		return true
	}
	for _, state := range f.States {
		if s.State == state {
			return true
		}
	}
	return false
}

// ListExecs returns the execs a filter matches, newest first.
func ListExecs(f Filter) []Exec {
	mu.RLock()
	defer mu.RUnlock()
	l := make([]Exec, 0, len(execs))
	for _, s := range execs {
		if f.match(s) {
			l = append(l, *s)
		}
	}
	sort.Slice(l, func(i, j int) bool { return l[i].StartedAt.After(l[j].StartedAt) })
	return l
}

// ListOrchestrations returns every orchestration still known, newest first.
func ListOrchestrations(f Filter) []Orchestration {
	mu.RLock()
	defer mu.RUnlock()
	l := make([]Orchestration, 0, len(orchestrations))
	for _, o := range orchestrations {
		if f.Readable != nil && !f.Readable(o.Path) {
			continue
		}
		if !naming.MatchPatterns(f.Path, o.Path) {
			continue
		}
		if f.Node != "" && o.Node != f.Node {
			continue
		}
		if len(f.States) > 0 {
			var found bool
			for _, state := range f.States {
				if o.State == state {
					found = true
					break
				}
			}
			if !found {
				continue
			}
		}
		l = append(l, *o)
	}
	sort.Slice(l, func(i, j int) bool { return l[i].StartedAt.After(l[j].StartedAt) })
	return l
}

// purgeExecs drops the ended execs that are too old or too many.
// The caller holds the lock.
func purgeExecs() {
	deadline := time.Now().Add(-MaxAge)
	ended := make([]*Exec, 0, len(execs))
	for id, s := range execs {
		if s.EndedAt == nil {
			continue
		}
		if s.EndedAt.Before(deadline) {
			delete(execs, id)
			continue
		}
		ended = append(ended, s)
	}
	if len(ended) <= MaxEntries {
		return
	}
	sort.Slice(ended, func(i, j int) bool { return ended[i].EndedAt.Before(*ended[j].EndedAt) })
	for _, s := range ended[:len(ended)-MaxEntries] {
		delete(execs, s.ExecID)
	}
}

// purgeOrchestrations drops the ended orchestrations that are too old or too
// many. The caller holds the lock.
func purgeOrchestrations() {
	deadline := time.Now().Add(-MaxAge)
	ended := make([]*Orchestration, 0, len(orchestrations))
	for id, o := range orchestrations {
		if o.EndedAt == nil {
			continue
		}
		if o.EndedAt.Before(deadline) {
			delete(orchestrations, id)
			forget(id)
			continue
		}
		ended = append(ended, o)
	}
	if len(ended) <= MaxEntries {
		return
	}
	sort.Slice(ended, func(i, j int) bool { return ended[i].EndedAt.Before(*ended[j].EndedAt) })
	for _, o := range ended[:len(ended)-MaxEntries] {
		delete(orchestrations, o.OrchestrationID)
		forget(o.OrchestrationID)
	}
}

// forget drops the bookkeeping of an orchestration that is no longer held.
// The caller holds the lock.
func forget(id string) {
	delete(participants, id)
	for key, orchestrationID := range monitorOrchestration {
		if orchestrationID == id {
			delete(monitorOrchestration, key)
		}
	}
}

// Purge drops what is too old, whether or not anything ended lately.
func Purge() {
	mu.Lock()
	defer mu.Unlock()
	purgeExecs()
	purgeOrchestrations()
}

// reset empties the tables. For tests.
func reset() {
	mu.Lock()
	defer mu.Unlock()
	execs = make(map[string]*Exec)
	orchestrations = make(map[string]*Orchestration)
	participants = make(map[string]map[string]bool)
	monitorOrchestration = make(map[string]string)
	leftOnDeletion = make(map[string]string)
	failures = make(map[string][]string)
}

// IDString renders an id, empty when it carries none, so a session that
// belongs to no orchestration does not report belonging to the nil one.
func IDString(id xsession.ID) string {
	if id.IsZero() {
		return ""
	}
	return id.String()
}

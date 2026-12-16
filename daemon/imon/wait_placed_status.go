package imon

import (
	"time"

	"github.com/google/uuid"

	"github.com/opensvc/om3/v3/core/instance"
)

// placedStatusGrace is how long a placement waits for an instance status
// before it decides on the status it holds.
//
// A status can arrive late for two reasons:
//   - on the source, the stop command exits before the status it posted
//     reaches the monitor: the status goes through the daemon api and the
//     instance status manager, in no set order with the end of the stop;
//   - on the destination, the status of the source can come after its done,
//     in a later heartbeat message, when the source runs an older version
//     that said done as the stop ended.
var placedStatusGrace = 5 * time.Second

// placedStatusWait is a wait of a placement for an instance status.
//
// It records when the wait started and for which orchestration. A wait
// left by an orchestration is not reused by the next one: the next
// orchestration starts a new wait, with a full grace.
//
// refreshed says the source already asked a status refresh during this
// wait.
type placedStatusWait struct {
	since           time.Time
	orchestrationID uuid.UUID
	refreshed       bool
}

// placedStatusWaitElapsed says whether the wait w lasted placedStatusGrace.
//
// The first call for an orchestration starts the wait and returns started
// true. Each call arms placedStatusTimer for the time left, so that the
// orchestration runs again when the grace ends.
func (t *Manager) placedStatusWaitElapsed(w *placedStatusWait) (elapsed, started bool) {
	if w.since.IsZero() || w.orchestrationID != t.state.OrchestrationID {
		*w = placedStatusWait{since: time.Now(), orchestrationID: t.state.OrchestrationID}
		t.placedStatusTimer.Reset(placedStatusGrace)
		return false, true
	}
	if left := placedStatusGrace - time.Since(w.since); left > 0 {
		t.placedStatusTimer.Reset(left)
		return false, false
	}
	return true, false
}

// waitPlacedStopStatus holds the done of the source of a placement, its
// stop succeeded, until its instance status says stopped.
//
// Without this wait, the source said done as the stop command exited,
// while the status the command posted reached the monitor by another way,
// in no set order. The destination could then read the done before the
// stopped status, find the object still up on the source, and end the
// placement failed: the object stayed down, and the ha orchestration of
// the source started it again there.
//
// The steps of the wait:
//   - the status the stop posted is likely already queued: its arrival
//     orchestrates again, and the source says done then;
//   - after placedStatusGrace, the status is refreshed once, in case the
//     post of the stop did not reach the daemon;
//   - after another placedStatusGrace, the instance still not stopped is a
//     stop that failed: the instance goes to stop failed.
func (t *Manager) waitPlacedStopStatus() {
	w := &t.placedStopWait
	elapsed, started := t.placedStatusWaitElapsed(w)
	switch {
	case started:
		t.loggerWithState().Debugf("stop succeeded, wait for the instance status, %s now, to say stopped", t.instStatus[t.localhost].Avail)
	case !elapsed:
	case !w.refreshed:
		t.loggerWithState().Infof("instance status still %s %s after the stop: refresh it", t.instStatus[t.localhost].Avail, placedStatusGrace)
		w.since = time.Now()
		w.refreshed = true
		t.placedStatusTimer.Reset(placedStatusGrace)
		t.requestStatusRefresh(t.instConfig.Priority)
	default:
		t.loggerWithState().Warnf("orchestration %s: the stop succeeded but the instance status is still %s after a refresh: stop failed",
			t.state.GlobalExpect, t.instStatus[t.localhost].Avail)
		t.stopPlacedStatusWait(w)
		t.transitionTo(instance.MonitorStateStopFailure)
	}
}

// waitPlacedGiveUp says whether the destination of a placement must wait
// before it ends the placement failed.
//
// The destination ends the placement failed when every peer is done and
// one peer still has the object up: the source did not stop it. But the
// status the destination holds for the source can be the one of before the
// stop. A source of this version says done only after its stopped status
// (see waitPlacedStopStatus). A source of an older version said done as
// the stop ended, and its stopped status could come later, in another
// heartbeat message. The destination thus waits placedStatusGrace before
// it gives up; the object seen down meanwhile starts it.
func (t *Manager) waitPlacedGiveUp() bool {
	elapsed, started := t.placedStatusWaitElapsed(&t.placedGiveUpWait)
	if started {
		t.loggerWithState().Infof("all peer orchestrations are done but object avail is %s: wait %s for the status of the peers",
			t.objStatus.Avail, placedStatusGrace)
	}
	return !elapsed
}

// stopPlacedStatusWait ends the wait w. It stops placedStatusTimer when
// no other placement wait runs.
func (t *Manager) stopPlacedStatusWait(w *placedStatusWait) {
	*w = placedStatusWait{}
	if t.placedStopWait.since.IsZero() && t.placedGiveUpWait.since.IsZero() {
		t.placedStatusTimer.Stop()
	}
}

// onPlacedStatusTimer runs the orchestration again when the grace of a
// placement wait ends.
func (t *Manager) onPlacedStatusTimer() {
	t.onChange()
}

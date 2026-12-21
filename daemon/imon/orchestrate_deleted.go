package imon

import (
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/util/file"
)

func (t *Manager) orchestrateDeleted() {
	t.log.Tracef("orchestrateDeleted starting from %s", t.state.State)
	switch t.state.State {
	case instance.MonitorStateDeleteSuccess:
		t.deletedFromDeleted()
	case instance.MonitorStateIdle,
		instance.MonitorStateBootFailed,
		instance.MonitorStateFreezeFailure,
		instance.MonitorStateProvisionFailure,
		instance.MonitorStateStartFailure,
		instance.MonitorStateEvicted,
		instance.MonitorStateStopFailure,
		instance.MonitorStateUnfreezeFailure,
		instance.MonitorStateUnprovisionFailure,
		instance.MonitorStatePurgeFailed:
		t.deletedFromIdle()
	case instance.MonitorStateDeleteFailure:
		t.deletedFromDeleteFailed()
	case instance.MonitorStateWaitChildren:
		t.deletedFromWaitChildren()
	case instance.MonitorStateDeleteProgress:
	default:
		t.log.Warnf("orchestrateDeleted has no solution from state %s", t.state.State)
	}
}

func (t *Manager) deletedFromIdle() {
	if t.setWaitChildren() || t.waitPeersStarting() {
		return
	}
	t.deleteTried, t.deleteTriedID = true, t.state.OrchestrationID
	t.queueAction(t.crmDelete, instance.MonitorStateDeleteProgress, instance.MonitorStateDeleteSuccess, instance.MonitorStateDeleteFailure)
	return
}

// deletedFromDeleted waits for the end of the monitor, which goes with the
// instance config once the config file is seen removed, and deletes the
// instance again when the file is back.
//
// A command that loaded the config before the delete, and wrote it after,
// as a client of an older version or a copy of the file, brings the file
// back. Written within the delay the removal is announced after, the removal
// is never announced: the monitor lived on in this state, holding the global
// expect and the orchestration id for good, the peers refusing the config of
// an object being removed, and every later request refused as already in
// progress. The delete was asked for and the write lost the race: the
// instance is deleted again, as v2 did while the object was known.
//
// A file written after the removal is announced is another object: the
// monitor ends with the instance config, and a new one starts on the file,
// as on a create after a delete, which the daemon can not tell from a late
// write.
//
// Once only: a file back after the second delete, or one the delete does not
// remove, as a protected one, is a delete failed, a state that is not tried
// again, and the orchestration ends on it.
func (t *Manager) deletedFromDeleted() {
	if !file.Exists(t.path.ConfigFile()) {
		t.log.Warnf("have been deleted, we should die soon")
		return
	}
	id := t.state.OrchestrationID
	if t.deletedAgain && t.deletedAgainID == id {
		t.log.Errorf("the config file %s is back again after the second delete of the orchestration %s: delete failed", t.path.ConfigFile(), id)
		t.state.StateReason = "the config file was written again after each of the two deletes"
		t.transitionTo(instance.MonitorStateDeleteFailure)
		t.done()
		return
	}
	t.deletedAgain, t.deletedAgainID = true, id
	t.deleteTried, t.deleteTriedID = true, id
	t.log.Warnf("the config file %s is back after the delete, written by a command that read it before: delete again", t.path.ConfigFile())
	t.queueAction(t.crmDelete, instance.MonitorStateDeleteProgress, instance.MonitorStateDeleteSuccess, instance.MonitorStateDeleteFailure)
}

func (t *Manager) deletedFromWaitChildren() {
	if t.setWaitChildren() {
		return
	}
	t.deleteTried, t.deleteTriedID = true, t.state.OrchestrationID
	t.queueAction(t.crmDelete, instance.MonitorStateDeleteProgress, instance.MonitorStateDeleteSuccess, instance.MonitorStateDeleteFailure)
	return
}

// deletedFromDeleteFailed ends the orchestration on the local instance when
// its delete failed, and runs the delete an operator asks again.
//
// A failed action is not tried again: nothing was left to run the delete,
// and nothing said the orchestration done. The monitor held the global
// expect and the orchestration id for good, the orchestration listed
// running, and every later request was refused as already in progress. The
// orchestration is now done here, as a purge is on a purge failed and as v2
// aborted a delete on a delete failed: it ends failed, the failure left in
// the state for the operator to read.
//
// A delete that failed and removed the config file all the same reached
// what was asked: the monitor goes with the instance config, as from the
// deleted state, and the orchestration ends with it.
//
// A delete failed found by another orchestration is the failure of one that
// ended: the operator asks for the delete again, knowing it failed, and it
// is run, as from the other failures a delete has nothing to keep of.
func (t *Manager) deletedFromDeleteFailed() {
	if !t.deleteTried || t.deleteTriedID != t.state.OrchestrationID {
		t.log.Infof("the delete failed before this orchestration: delete again, as asked")
		t.transitionTo(instance.MonitorStateIdle)
		t.deletedFromIdle()
		return
	}
	if !file.Exists(t.path.ConfigFile()) {
		t.log.Infof("the delete failed with the config file removed: the instance goes with it")
		return
	}
	if t.state.OrchestrationIsDone {
		return
	}
	if t.state.StateReason == "" {
		t.state.StateReason = "the delete left the config file: see the log of the instance"
	}
	t.loggerWithState().Infof("local instance delete failed -> set done")
	t.done()
}

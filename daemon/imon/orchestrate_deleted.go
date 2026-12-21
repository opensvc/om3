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
		instance.MonitorStateUnprovisionFailure:
		t.deletedFromIdle()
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
	t.log.Warnf("the config file %s is back after the delete, written by a command that read it before: delete again", t.path.ConfigFile())
	t.queueAction(t.crmDelete, instance.MonitorStateDeleteProgress, instance.MonitorStateDeleteSuccess, instance.MonitorStateDeleteFailure)
}

func (t *Manager) deletedFromWaitChildren() {
	if t.setWaitChildren() {
		return
	}
	t.queueAction(t.crmDelete, instance.MonitorStateDeleteProgress, instance.MonitorStateDeleteSuccess, instance.MonitorStateDeleteFailure)
	return
}

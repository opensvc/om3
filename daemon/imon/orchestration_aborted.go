package imon

import (
	"github.com/google/uuid"

	"github.com/opensvc/om3/v3/core/instance"
)

func (t *Manager) orchestrateAborted() {
	t.publishOrchestrationAborted()
	t.log.Infof("abort orchestration: unset global expect")
	t.change = true
	t.state.GlobalExpectOptions = nil
	t.state.OrchestrationIsDone = true
	t.leaveWaitFiles()
	t.updateIfChange()
}

// abortLeavesState says the state of the instance is left as it is by the
// abort globalExpect, when one: an instance with no orchestration in
// progress keeps the failure an action left it in, which an abort with
// nothing to abort here is no clear of. Reset to idle, the start failed of a
// restart that failed was erased by an abort that only came after it. An
// instance whose orchestration is aborted is put back to idle, as before.
func (t *Manager) abortLeavesState(globalExpect instance.MonitorGlobalExpect) bool {
	return globalExpect == instance.MonitorGlobalExpectAborted &&
		t.state.OrchestrationID == uuid.Nil &&
		t.state.State.IsOneOf(instance.MonitorStatesFailure...)
}

package imon

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/testhelper"
)

// The config file written again after the delete removed it, by a command
// that loaded it before, the monitor in the deleted state deletes the
// instance again, as v2 did while the object was known: it waited for an end
// that never came, the removal of the file never announced, holding the
// orchestration for good, every later delete refused as already in progress
// (card 361).
//
// Once only: a file back after the second delete is a delete failed, which
// is not tried again, and the orchestration is done on it.
func TestADeletedInstanceWhoseConfigCameBackIsDeletedAgainOnce(t *testing.T) {
	testhelper.Setup(t)
	t.Cleanup(func() { rawconfig.Load(map[string]string{}) })
	m := newTestManager(&pubSpy{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m.ctx = ctx
	m.path = naming.Path{Namespace: "test", Kind: naming.KindCfg, Name: "obj"}
	m.state.State = instance.MonitorStateDeleteSuccess
	m.state.GlobalExpect = instance.MonitorGlobalExpectDeleted
	m.state.OrchestrationID = uuid.New()
	m.instStatus[m.localhost] = instance.Status{Avail: status.NotApplicable}

	var queued []instance.MonitorState
	testQueueAction = func(newState, successState, errorState instance.MonitorState) {
		queued = append(queued, newState, successState, errorState)
	}
	t.Cleanup(func() { testQueueAction = nil })
	cf := m.path.ConfigFile()
	writeBack := func() {
		require.NoError(t, os.MkdirAll(filepath.Dir(cf), 0755))
		require.NoError(t, os.WriteFile(cf, []byte("[DEFAULT]\nid = 7a87a5d8-dd17-4dc1-a2d6-25c4c7d43b61\n"), 0600))
	}

	m.orchestrateDeleted()
	require.Empty(t, queued, "the config file gone, the monitor waits for its end")
	require.Equal(t, instance.MonitorStateDeleteSuccess, m.state.State)

	writeBack()
	m.orchestrateDeleted()
	require.Equal(t, []instance.MonitorState{
		instance.MonitorStateDeleteProgress,
		instance.MonitorStateDeleteSuccess,
		instance.MonitorStateDeleteFailure,
	}, queued, "the config file is back: the instance is deleted again")
	require.False(t, m.state.OrchestrationIsDone)

	// The second delete removed the file: the monitor waits for its end
	// again.
	queued = nil
	require.NoError(t, os.Remove(cf))
	m.state.State = instance.MonitorStateDeleteSuccess
	m.orchestrateDeleted()
	require.Empty(t, queued)
	require.Equal(t, instance.MonitorStateDeleteSuccess, m.state.State)
	require.False(t, m.state.OrchestrationIsDone)

	// Back a second time: not deleted a third time.
	writeBack()
	m.orchestrateDeleted()
	assert.Empty(t, queued, "the delete is not tried a third time")
	assert.Equal(t, instance.MonitorStateDeleteFailure, m.state.State)
	assert.NotEmpty(t, m.state.StateReason)
	assert.True(t, m.state.OrchestrationIsDone, "the orchestration is done here, failed, for it to end")
	assert.True(t, m.state.State.IsOneOf(instance.MonitorStatesFailure...), "the verdict of the orchestration counts the state as a failure")

	t.Run("a later delete orchestration deletes again once too", func(t *testing.T) {
		m.state.State = instance.MonitorStateDeleteSuccess
		m.state.OrchestrationID = uuid.New()
		m.state.OrchestrationIsDone = false
		m.orchestrateDeleted()
		assert.Equal(t, instance.MonitorStateDeleteProgress, queued[0])
	})
}

func newDeleteFailedManager(t *testing.T) (*Manager, *[]instance.MonitorState, string) {
	t.Helper()
	testhelper.Setup(t)
	t.Cleanup(func() { rawconfig.Load(map[string]string{}) })
	m := newTestManager(&pubSpy{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m.ctx = ctx
	m.path = naming.Path{Namespace: "test", Kind: naming.KindCfg, Name: "obj"}
	m.state.State = instance.MonitorStateDeleteFailure
	m.state.GlobalExpect = instance.MonitorGlobalExpectDeleted
	m.state.OrchestrationID = uuid.New()
	m.instStatus[m.localhost] = instance.Status{Avail: status.NotApplicable}
	var queued []instance.MonitorState
	testQueueAction = func(newState, _, _ instance.MonitorState) { queued = append(queued, newState) }
	t.Cleanup(func() { testQueueAction = nil })
	cf := m.path.ConfigFile()
	require.NoError(t, os.MkdirAll(filepath.Dir(cf), 0755))
	require.NoError(t, os.WriteFile(cf, []byte("[DEFAULT]\nid = 7a87a5d8-dd17-4dc1-a2d6-25c4c7d43b61\n"), 0600))
	return m, &queued, cf
}

// A delete that failed is not tried again by its orchestration, which is
// done on it, to end failed: nothing said it done, and the monitor held the
// global expect and the orchestration id for good, every later request
// refused as already in progress.
func TestADeleteFailedEndsItsOrchestration(t *testing.T) {
	m, queued, _ := newDeleteFailedManager(t)
	m.deleteTried, m.deleteTriedID = true, m.state.OrchestrationID

	m.orchestrateDeleted()
	assert.Empty(t, *queued, "a failed delete is not tried again")
	assert.Equal(t, instance.MonitorStateDeleteFailure, m.state.State, "the failure is left for the operator to read")
	assert.True(t, m.state.OrchestrationIsDone, "the orchestration is done here, for it to end")
}

// A delete that failed with the config file removed all the same reached
// what was asked: the monitor goes with the instance config, and the
// orchestration is not said failed on it.
func TestADeleteFailedWithTheConfigGoneWaitsForItsEnd(t *testing.T) {
	m, queued, cf := newDeleteFailedManager(t)
	m.deleteTried, m.deleteTriedID = true, m.state.OrchestrationID
	require.NoError(t, os.Remove(cf))

	m.orchestrateDeleted()
	assert.Empty(t, *queued)
	assert.False(t, m.state.OrchestrationIsDone)
}

// A delete asked again of an instance whose delete failed, in an
// orchestration that ended, is run: it was left with no solution, the new
// orchestration held for good too. So is the delete of an instance whose
// purge failed.
func TestADeleteAskedAgainAfterADeleteFailedIsRun(t *testing.T) {
	for _, state := range []instance.MonitorState{instance.MonitorStateDeleteFailure, instance.MonitorStatePurgeFailed} {
		m, queued, _ := newDeleteFailedManager(t)
		m.state.State = state
		// The delete of the orchestration before.
		m.deleteTried, m.deleteTriedID = true, uuid.New()

		m.orchestrateDeleted()
		assert.Equal(t, []instance.MonitorState{instance.MonitorStateDeleteProgress}, *queued, "from %s", state)
		assert.False(t, m.state.OrchestrationIsDone, "from %s", state)
		assert.Equal(t, m.state.OrchestrationID, m.deleteTriedID, "from %s", state)

		// Failed again: its own failure now.
		*queued = nil
		m.state.State = instance.MonitorStateDeleteFailure
		m.orchestrateDeleted()
		assert.Empty(t, *queued, "from %s", state)
		assert.True(t, m.state.OrchestrationIsDone, "from %s", state)
	}
}

// A purge asked of an instance whose delete failed goes on as from idle: it
// was left with no solution.
func TestAPurgeGoesOnFromADeleteFailed(t *testing.T) {
	m, _, _ := newDeleteFailedManager(t)
	m.state.GlobalExpect = instance.MonitorGlobalExpectPurged

	m.orchestratePurged()
	assert.Equal(t, instance.MonitorStateUnprovisionSuccess, m.state.State, "a cfg has nothing to unprovision: next is its delete")
}

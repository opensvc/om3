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

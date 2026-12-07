package imon

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/daemon/msgbus"
)

// A request is answered when it is read, and what it changed is published
// with the next delayed update: the monitor published is the one from before
// the request when the requester reads its answer.
func TestARequestIsAnsweredBeforeItsChangeIsPublished(t *testing.T) {
	pub := &pubSpy{}
	m := newTestManager(pub)
	m.state.LocalExpect = instance.MonitorLocalExpectStarted
	instance.MonitorData.Set(m.path, m.localhost, m.state.DeepCopy())
	defer instance.MonitorData.Unset(m.path, m.localhost)

	shutdown := instance.MonitorLocalExpectShutdown
	idle := instance.MonitorStateIdle
	msg, answer := msgbus.NewSetInstanceMonitorWithErr(context.Background(), m.path, m.localhost, instance.MonitorUpdate{
		CandidateOrchestrationID: uuid.New(),
		LocalExpect:              &shutdown,
		State:                    &idle,
	})
	m.onSetInstanceMonitor(msg)

	require.NoError(t, answer.Receive(), "the request is taken")
	assert.Equal(t, instance.MonitorLocalExpectShutdown, m.state.LocalExpect)
	assert.True(t, m.delayTimerEnabled, "the update is delayed")
	for _, i := range pub.msgs {
		_, ok := i.(*msgbus.InstanceMonitorUpdated)
		assert.False(t, ok, "no monitor is published yet")
	}
	published := instance.MonitorData.GetByPathAndNode(m.path, m.localhost)
	assert.Equal(t, instance.MonitorLocalExpectStarted, published.LocalExpect, "the monitor published is the one from before the request")
}

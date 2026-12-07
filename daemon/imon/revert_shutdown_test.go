package imon

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/daemon/msgbus"
)

// askShutdown has the monitor read the ask of the daemon shutdown id.
func askShutdown(t *testing.T, m *Manager, id uuid.UUID) {
	t.Helper()
	shutdown := instance.MonitorLocalExpectShutdown
	idle := instance.MonitorStateIdle
	msg, answer := msgbus.NewSetInstanceMonitorWithErr(context.Background(), m.path, m.localhost, instance.MonitorUpdate{
		CandidateOrchestrationID: id,
		LocalExpect:              &shutdown,
		State:                    &idle,
	})
	m.onSetInstanceMonitor(msg)
	require.NoError(t, answer.Receive(), "the shutdown is taken")
}

// revertShutdown has the monitor read the revert of the daemon shutdown id.
func revertShutdown(t *testing.T, m *Manager, id uuid.UUID) {
	t.Helper()
	msg, answer := msgbus.NewSetInstanceMonitorWithErr(context.Background(), m.path, m.localhost, instance.MonitorUpdate{
		RevertShutdownID: id,
	})
	m.onSetInstanceMonitor(msg)
	require.NoError(t, answer.Receive(), "the revert is no error, undoing something or not")
}

// The revert of a daemon shutdown gives back the local expect the monitor
// left for it, not the one published when the shutdown was asked: published
// with a delay, that one is from before the last change of the monitor, as
// the started of an instance its user was stopping. Given back, it turned on
// again the monitoring of an instance stopped.
func TestARevertedShutdownGivesBackTheLocalExpectTheMonitorLeft(t *testing.T) {
	for _, before := range []instance.MonitorLocalExpect{
		instance.MonitorLocalExpectNone,
		instance.MonitorLocalExpectStarted,
		instance.MonitorLocalExpectEvicted,
	} {
		t.Run(before.String(), func(t *testing.T) {
			m := newTestManager(&pubSpy{})
			m.instStatus[m.localhost] = instance.Status{Avail: status.Up}
			published := m.state.DeepCopy()
			published.LocalExpect = instance.MonitorLocalExpectStarted
			instance.MonitorData.Set(m.path, m.localhost, published)
			defer instance.MonitorData.Unset(m.path, m.localhost)
			m.state.LocalExpect = before

			id := uuid.New()
			askShutdown(t, m, id)
			require.Equal(t, instance.MonitorLocalExpectShutdown, m.state.LocalExpect)
			require.Equal(t, id, m.state.OrchestrationID)

			revertShutdown(t, m, id)
			assert.Equal(t, before, m.state.LocalExpect, "the local expect left for the shutdown is given back")
			assert.Equal(t, uuid.Nil, m.state.OrchestrationID, "the id of the shutdown is dropped with it")
		})
	}
}

// A monitor that never took the shutdown, as one started again since it was
// asked, or one whose ask was dropped, keeps the local expect it has: the
// revert undoes a shutdown, and sets nothing on a monitor not in one.
func TestARevertedShutdownLeavesAMonitorNotInShutdown(t *testing.T) {
	for _, current := range []instance.MonitorLocalExpect{
		instance.MonitorLocalExpectNone,
		instance.MonitorLocalExpectStarted,
		instance.MonitorLocalExpectEvicted,
	} {
		t.Run(current.String(), func(t *testing.T) {
			pub := &pubSpy{}
			m := newTestManager(pub)
			m.state.LocalExpect = current

			revertShutdown(t, m, uuid.New())
			assert.Equal(t, current, m.state.LocalExpect)
			for _, i := range pub.msgs {
				_, ok := i.(*msgbus.InstanceMonitorUpdated)
				assert.False(t, ok, "nothing changed, no monitor is published")
			}
		})
	}
}

// A monitor in the local expect shutdown of another daemon shutdown, asked
// after the one reverted, is left to it: the revert of a shutdown undoes
// that shutdown only, and the last asked gets back what the first left.
func TestARevertedShutdownLeavesTheShutdownAskedAfter(t *testing.T) {
	m := newTestManager(&pubSpy{})
	m.instStatus[m.localhost] = instance.Status{Avail: status.Up}
	m.state.LocalExpect = instance.MonitorLocalExpectStarted

	former, latter := uuid.New(), uuid.New()
	askShutdown(t, m, former)
	askShutdown(t, m, latter)

	revertShutdown(t, m, former)
	assert.Equal(t, instance.MonitorLocalExpectShutdown, m.state.LocalExpect, "the shutdown asked after goes on")

	revertShutdown(t, m, latter)
	assert.Equal(t, instance.MonitorLocalExpectStarted, m.state.LocalExpect, "the local expect left for the first shutdown is given back")
}

// A shutdown reverted is over: a second revert of it, as one queued twice,
// changes nothing of a monitor that went into the shutdown of no one since.
func TestAShutdownIsRevertedOnce(t *testing.T) {
	m := newTestManager(&pubSpy{})
	m.state.LocalExpect = instance.MonitorLocalExpectStarted

	id := uuid.New()
	askShutdown(t, m, id)
	revertShutdown(t, m, id)
	m.state.LocalExpect = instance.MonitorLocalExpectShutdown

	revertShutdown(t, m, id)
	assert.Equal(t, instance.MonitorLocalExpectShutdown, m.state.LocalExpect)
}

// An instance the failed shutdown did take down is given none back, not the
// started it left: the resource restart would start it again once the node
// is idle, where what runs on a daemon going on after a failed shutdown is
// the operator's to say. One still up, the shutdown not having reached it,
// is given back its started, and one evicted stays evicted.
func TestARevertedShutdownGivesNoneToAnInstanceItTookDown(t *testing.T) {
	for _, c := range []struct {
		before   instance.MonitorLocalExpect
		avail    status.T
		expected instance.MonitorLocalExpect
	}{
		{instance.MonitorLocalExpectStarted, status.Down, instance.MonitorLocalExpectNone},
		{instance.MonitorLocalExpectStarted, status.StandbyDown, instance.MonitorLocalExpectNone},
		{instance.MonitorLocalExpectStarted, status.Warn, instance.MonitorLocalExpectNone},
		{instance.MonitorLocalExpectStarted, status.Up, instance.MonitorLocalExpectStarted},
		{instance.MonitorLocalExpectEvicted, status.Down, instance.MonitorLocalExpectEvicted},
		{instance.MonitorLocalExpectNone, status.Up, instance.MonitorLocalExpectNone},
	} {
		t.Run(c.before.String()+" "+c.avail.String(), func(t *testing.T) {
			m := newTestManager(&pubSpy{})
			m.state.LocalExpect = c.before
			id := uuid.New()
			askShutdown(t, m, id)
			m.instStatus[m.localhost] = instance.Status{Avail: c.avail}
			revertShutdown(t, m, id)
			assert.Equal(t, c.expected, m.state.LocalExpect)
		})
	}
}

package imon

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/xsession"
)

// progress has the monitor read the state a command of the session reports.
func (s *shuttingTest) progress(sessionID xsession.ID, state instance.MonitorState) {
	s.onProgressInstanceMonitor(&msgbus.ProgressInstanceMonitor{Path: s.path, Node: s.localhost, SessionID: sessionID, State: state})
}

// orphaned has the monitor read the end of the process of the command of the
// session, as the api publishes it.
func (s *shuttingTest) orphaned(sessionID xsession.ID) {
	s.onProgressInstanceMonitor(&msgbus.ProgressInstanceMonitor{Path: s.path, Node: s.localhost, SessionID: sessionID, State: instance.MonitorStateIdle, IsOrphaned: true})
}

// A command killed reports no end of its action: the instance stayed in the
// state of the action, and the daemon shutdown asked then, or after, waited
// for the end of an action no process ran, until its timeout. The end of the
// process is the end of the action, and the instance is shut down, whatever
// the status held: the action left it unknown.
func TestAShutdownDoesNotWaitForTheActionOfACommandKilled(t *testing.T) {
	for _, state := range []instance.MonitorState{
		instance.MonitorStateStartProgress,
		instance.MonitorStateStopProgress,
		instance.MonitorStateShutdownProgress,
		instance.MonitorStateProvisionProgress,
		instance.MonitorStateUnprovisionProgress,
		instance.MonitorStateFreezeProgress,
		instance.MonitorStateUnfreezeProgress,
		instance.MonitorStateBootProgress,
		instance.MonitorStateDeleteProgress,
	} {
		for name, killedFirst := range map[string]bool{"killed before the ask": true, "killed after the ask": false} {
			t.Run(state.String()+" "+name, func(t *testing.T) {
				s := newShuttingTest(t, instance.MonitorStateIdle)
				sessionID := xsession.NewSessionID(uuid.New())
				s.progress(sessionID, state)
				id := uuid.New()
				if killedFirst {
					s.orphaned(sessionID)
					require.Equal(t, instance.MonitorStateIdle, s.state.State)
					s.ask(t, id)
				} else {
					s.ask(t, id)
					s.orchestrate()
					require.Empty(t, s.queued, "the action running is waited for")
					s.orphaned(sessionID)
				}
				s.orchestrate()
				assert.Equal(t, shuttingQueued, s.queued, "the instance is shut down")
				assert.Equal(t, id, s.state.OrchestrationID)
			})
		}
	}
}

// The instance of a command killed goes back to idle, for the orchestrations
// to go on, its session forgotten.
func TestTheActionOfACommandKilledEnds(t *testing.T) {
	s := newShuttingTest(t, instance.MonitorStateIdle)
	s.nodeMonitor[s.localhost] = node.Monitor{State: node.MonitorStateIdle}
	sessionID := xsession.NewSessionID(uuid.New())
	s.progress(sessionID, instance.MonitorStateStopProgress)
	require.Equal(t, instance.MonitorStateStopProgress, s.state.State)

	s.orphaned(sessionID)
	assert.Equal(t, instance.MonitorStateIdle, s.state.State)
	assert.True(t, s.state.SessionID.IsZero())
	assert.Equal(t, instance.MonitorStateIdle, s.lastPublished(t).State, "the peers and the daemon shutdown read it")
}

// The process of every command ends: the end of one that reported the end
// of its action, or its failure, changes nothing, nor does it end the action
// another command runs since.
func TestTheEndOfACommandThatReportedItsEndChangesNothing(t *testing.T) {
	sessionID := xsession.NewSessionID(uuid.New())
	other := xsession.NewSessionID(uuid.New())
	for name, tc := range map[string]struct {
		then   func(s *shuttingTest)
		expect instance.MonitorState
	}{
		"ended": {
			then:   func(s *shuttingTest) { s.progress(sessionID, instance.MonitorStateIdle) },
			expect: instance.MonitorStateIdle,
		},
		"failed": {
			then:   func(s *shuttingTest) { s.progress(sessionID, instance.MonitorStateStartFailure) },
			expect: instance.MonitorStateStartFailure,
		},
		"ended, another command stopping": {
			then: func(s *shuttingTest) {
				s.progress(sessionID, instance.MonitorStateIdle)
				s.progress(other, instance.MonitorStateStopProgress)
			},
			expect: instance.MonitorStateStopProgress,
		},
		"failed, cleared, the monitor starting": {
			then: func(s *shuttingTest) {
				s.progress(sessionID, instance.MonitorStateStartFailure)
				clear := instance.MonitorStateIdle
				s.onSetInstanceMonitor(&msgbus.SetInstanceMonitor{Path: s.path, Node: s.localhost, Value: instance.MonitorUpdate{State: &clear}})
				s.transitionTo(instance.MonitorStateStartProgress)
			},
			expect: instance.MonitorStateStartProgress,
		},
		"cleared, the monitor starting": {
			then: func(s *shuttingTest) {
				clear := instance.MonitorStateIdle
				s.onSetInstanceMonitor(&msgbus.SetInstanceMonitor{Path: s.path, Node: s.localhost, Value: instance.MonitorUpdate{State: &clear}})
				s.transitionTo(instance.MonitorStateStartProgress)
			},
			expect: instance.MonitorStateStartProgress,
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newShuttingTest(t, instance.MonitorStateIdle)
			s.nodeMonitor[s.localhost] = node.Monitor{State: node.MonitorStateIdle}
			s.progress(sessionID, instance.MonitorStateStartProgress)
			tc.then(s)
			s.orphaned(sessionID)
			assert.Equal(t, tc.expect, s.state.State)
		})
	}
}

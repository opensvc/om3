package imon

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/provisioned"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/daemon/msgbus"
)

// shuttingTest is the monitor of an instance up, in state, on a node
// shutting down, with the actions it queues and what it publishes.
type shuttingTest struct {
	*Manager
	pub *pubSpy

	// queued are the states of the actions queued, not run.
	queued []instance.MonitorState
}

func newShuttingTest(t *testing.T, state instance.MonitorState) *shuttingTest {
	t.Helper()
	s := &shuttingTest{pub: &pubSpy{}}
	s.Manager = newTestManager(s.pub)
	m := s.Manager
	m.ctx = context.Background()
	m.logBase = m.log
	m.updateLimiter = rate.NewLimiter(rate.Inf, 1)
	m.nodeMonitor = map[string]node.Monitor{m.localhost: {State: node.MonitorStateShutdownProgress}}
	m.nodeStatus = map[string]node.Status{m.localhost: {}}
	m.instStatus[m.localhost] = instance.Status{Avail: status.Up}
	m.state.State = state
	m.state.LocalExpect = instance.MonitorLocalExpectStarted
	testQueueAction = func(newState, _, _ instance.MonitorState) {
		s.queued = append(s.queued, newState)
	}
	t.Cleanup(func() {
		testQueueAction = nil
		instance.MonitorData.Unset(m.path, m.localhost)
	})
	return s
}

// ask has the monitor read the ask of the daemon shutdown id, as the daemon
// shutdown sends it: no state is set with it.
func (s *shuttingTest) ask(t *testing.T, id uuid.UUID) {
	t.Helper()
	shutdown := instance.MonitorLocalExpectShutdown
	msg, answer := msgbus.NewSetInstanceMonitorWithErr(context.Background(), s.path, s.localhost, instance.MonitorUpdate{
		CandidateOrchestrationID: id,
		LocalExpect:              &shutdown,
	})
	s.onSetInstanceMonitor(msg)
	require.NoError(t, answer.Receive(), "the shutdown is taken")
}

// inOrchestration puts the instance in the orchestration of a global expect
// started this node accepted, which its peer node2 has not adopted yet, and
// returns its id.
func (s *shuttingTest) inOrchestration() uuid.UUID {
	id := uuid.New()
	s.scopeNodes = []string{s.localhost, "node2"}
	s.state.GlobalExpect = instance.MonitorGlobalExpectStarted
	s.state.GlobalExpectUpdatedAt = time.Now()
	s.state.OrchestrationID = id
	s.setNextPendingOrchestration()
	s.instMonitor["node2"] = instance.Monitor{
		State:                 instance.MonitorStateIdle,
		GlobalExpect:          instance.MonitorGlobalExpectNone,
		GlobalExpectUpdatedAt: s.state.GlobalExpectUpdatedAt.Add(-time.Hour),
	}
	return id
}

// lastPublished returns the last monitor published.
func (s *shuttingTest) lastPublished(t *testing.T) instance.Monitor {
	t.Helper()
	for i := len(s.pub.msgs) - 1; i >= 0; i-- {
		if e, ok := s.pub.msgs[i].(*msgbus.InstanceMonitorUpdated); ok {
			return e.Value
		}
	}
	t.Fatalf("no monitor is published")
	return instance.Monitor{}
}

var shuttingQueued = []instance.MonitorState{instance.MonitorStateShutdownProgress}

// An instance asked to shut down while a command of the user runs an action
// on it lets the action end, then shuts down from the state it ends on,
// idle or the failure the command announces. Set idle with the ask, the
// shutdown ran along the action; left out of the shutdown, as it was, the
// daemon was stopped under it.
func TestAShutdownAskedDuringAnActionOfTheUserWaitsForItsEnd(t *testing.T) {
	for _, state := range []instance.MonitorState{
		instance.MonitorStateStartProgress,
		instance.MonitorStateStopProgress,
		instance.MonitorStateShutdownProgress,
		instance.MonitorStateProvisionProgress,
		instance.MonitorStateRunning,
		instance.MonitorStateSyncing,
	} {
		for _, end := range []instance.MonitorState{instance.MonitorStateIdle, instance.MonitorStateStartFailure} {
			t.Run(state.String()+" to "+end.String(), func(t *testing.T) {
				s := newShuttingTest(t, state)
				id := uuid.New()
				s.ask(t, id)
				s.orchestrate()
				require.Equal(t, state, s.state.State, "the state of the action running is kept")
				require.Empty(t, s.queued, "no shutdown runs along the action")
				require.Equal(t, id, s.state.OrchestrationID)
				require.Equal(t, instance.MonitorLocalExpectShutdown, s.state.LocalExpect)

				s.onProgressInstanceMonitor(&msgbus.ProgressInstanceMonitor{Path: s.path, Node: s.localhost, State: end})
				s.orchestrate()
				assert.Equal(t, shuttingQueued, s.queued, "the instance is shut down once the action ended")
				assert.Equal(t, id, s.state.OrchestrationID, "under the id of the shutdown")
			})
		}
	}
}

// An action the monitor runs holds its loop: the ask of the shutdown is read
// once it ended, before or after the state it ends on. Either way the
// instance is shut down from that state, as the started of a start, which
// the shutdown did not know how to shut down from.
func TestAShutdownAskedDuringAnActionOfTheMonitorFollowsItsEnd(t *testing.T) {
	for name, askFirst := range map[string]bool{"ask read before the end of the action": true, "ask read after the end of the action": false} {
		for _, end := range []instance.MonitorState{instance.MonitorStateStartSuccess, instance.MonitorStateStartFailure} {
			t.Run(name+" "+end.String(), func(t *testing.T) {
				s := newShuttingTest(t, instance.MonitorStateStartProgress)
				s.inOrchestration()
				id := uuid.New()
				action := cmdOrchestrate{state: instance.MonitorStateStartProgress, newState: end}
				if askFirst {
					s.ask(t, id)
					s.needOrchestrate(action)
				} else {
					s.needOrchestrate(action)
					require.Empty(t, s.queued)
					s.ask(t, id)
					s.orchestrate()
				}
				assert.Equal(t, shuttingQueued, s.queued)
				assert.Equal(t, id, s.state.OrchestrationID)
			})
		}
	}
}

// The forced shutdown of a restart, running when the daemon shutdown is
// asked, is the shutdown of the instance: its end is the one of the daemon
// shutdown, under its id, and no second shutdown is run.
func TestAShutdownAskedDuringAShutdownOfTheMonitorTakesItsEnd(t *testing.T) {
	for _, end := range []instance.MonitorState{instance.MonitorStateShutdownSuccess, instance.MonitorStateShutdownFailure} {
		t.Run(end.String(), func(t *testing.T) {
			s := newShuttingTest(t, instance.MonitorStateShutdownProgress)
			id := uuid.New()
			s.ask(t, id)
			s.needOrchestrate(cmdOrchestrate{state: instance.MonitorStateShutdownProgress, newState: end})
			assert.Empty(t, s.queued)
			published := s.lastPublished(t)
			assert.Equal(t, end, published.State)
			assert.Equal(t, id, published.OrchestrationID, "the requester of the shutdown counts the monitors carrying its id")
		})
	}
}

// An instance in a wait or a step of an orchestration when its node shuts
// down drops it and shuts down: the node shutting down runs no orchestration
// but the shutdown, so the instance never went back to idle, and was neither
// asked nor waited for. The shutdown waits for no peer, as the one not
// seen adopting the global expect here. The requester of the orchestration
// this node accepted is told it is aborted.
func TestAShutdownDropsTheOrchestrationInProgress(t *testing.T) {
	for _, state := range []instance.MonitorState{
		instance.MonitorStateWaitParents,
		instance.MonitorStateWaitPriors,
		instance.MonitorStateWaitLeader,
		instance.MonitorStateWaitNonLeader,
		instance.MonitorStateWaitSyncs,
		instance.MonitorStateWaitDestination,
		instance.MonitorStateWaitFiles,
		instance.MonitorStateWaitAffinity,
		instance.MonitorStateWaitChildren,
		instance.MonitorStateReady,
		instance.MonitorStateRestarted,
		instance.MonitorStateStartSuccess,
		instance.MonitorStateStopSuccess,
		instance.MonitorStateUnfreezeSuccess,
		instance.MonitorStateProvisionSuccess,
		instance.MonitorStateStartFailure,
		instance.MonitorStateStopFailure,
		instance.MonitorStateEvicted,
		instance.MonitorStateIdle,
	} {
		t.Run(state.String(), func(t *testing.T) {
			s := newShuttingTest(t, state)
			dropped := s.inOrchestration()
			id := uuid.New()
			s.ask(t, id)
			s.orchestrate()
			assert.Equal(t, shuttingQueued, s.queued, "the instance is shut down")
			assert.Equal(t, id, s.state.OrchestrationID, "under the id of the shutdown")

			var aborted []string
			for _, i := range s.pub.msgs {
				if e, ok := i.(*msgbus.ObjectOrchestrationEnd); ok && e.Aborted {
					aborted = append(aborted, e.ID)
				}
			}
			assert.Equal(t, []string{dropped.String()}, aborted, "the orchestration dropped ends aborted")
		})
	}
}

// An instance done with an orchestration its peers are not done with holds
// the done flag until they are. Asked to shut down then, it was not shut
// down while a peer was waited for, then the end of the orchestration
// cleared the id of the shutdown, whose requester never saw its end.
func TestAShutdownIsNotHeldByTheOrchestrationDoneHere(t *testing.T) {
	for name, peerDone := range map[string]bool{"peer not done": false, "peer done": true} {
		t.Run(name, func(t *testing.T) {
			s := newShuttingTest(t, instance.MonitorStateIdle)
			s.waitConvergedOrchestrationMsg = make(map[string]string)
			dropped := s.inOrchestration()
			s.state.OrchestrationIsDone = true
			s.instMonitor["node2"] = instance.Monitor{
				State:                 instance.MonitorStateIdle,
				GlobalExpect:          instance.MonitorGlobalExpectStarted,
				GlobalExpectUpdatedAt: s.state.GlobalExpectUpdatedAt,
				OrchestrationID:       dropped,
				OrchestrationIsDone:   peerDone,
			}
			id := uuid.New()
			s.ask(t, id)
			s.orchestrate()
			assert.Equal(t, shuttingQueued, s.queued, "the instance is shut down")
			assert.Equal(t, id, s.state.OrchestrationID, "under the id of the shutdown")
			assert.False(t, s.state.OrchestrationIsDone, "the done of the orchestration dropped is not the one of the shutdown")
		})
	}
}

// An instance found down, idle or in the state a former shutdown left, is
// shut down at once, and says so under the id of the shutdown: its requester
// counts the monitors carrying its id.
func TestAShutdownOfAnInstanceDownIsDoneAtOnce(t *testing.T) {
	for _, state := range []instance.MonitorState{instance.MonitorStateIdle, instance.MonitorStateShutdownSuccess} {
		for _, avail := range []status.T{status.Down, status.StandbyDown} {
			t.Run(state.String()+" "+avail.String(), func(t *testing.T) {
				s := newShuttingTest(t, state)
				s.instStatus[s.localhost] = instance.Status{Avail: avail}
				id := uuid.New()
				s.ask(t, id)
				s.orchestrate()
				assert.Empty(t, s.queued, "nothing is left to shut down")
				published := s.lastPublished(t)
				assert.Equal(t, instance.MonitorStateShutdownSuccess, published.State)
				assert.Equal(t, id, published.OrchestrationID)
			})
		}
	}
}

// An instance asked to shut down during an action, or at its end, is shut
// down whatever the status the monitor holds: the status the action ended
// with may not be read yet, and the instance down before its start would be
// said shut down, the daemon stopped under it up.
func TestAShutdownAskedWhileBusyDoesNotTrustTheStatusHeld(t *testing.T) {
	for name, do := range map[string]func(*testing.T, *shuttingTest, uuid.UUID){
		"start of the user": func(t *testing.T, s *shuttingTest, id uuid.UUID) {
			s.ask(t, id)
			s.onProgressInstanceMonitor(&msgbus.ProgressInstanceMonitor{Path: s.path, Node: s.localhost, State: instance.MonitorStateIdle})
			s.orchestrate()
		},
		"start of the monitor, ask read before its end": func(t *testing.T, s *shuttingTest, id uuid.UUID) {
			s.ask(t, id)
			s.needOrchestrate(cmdOrchestrate{state: instance.MonitorStateStartProgress, newState: instance.MonitorStateStartSuccess})
		},
		"start of the monitor, ask read after its end": func(t *testing.T, s *shuttingTest, id uuid.UUID) {
			s.needOrchestrate(cmdOrchestrate{state: instance.MonitorStateStartProgress, newState: instance.MonitorStateStartSuccess})
			s.ask(t, id)
			s.orchestrate()
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newShuttingTest(t, instance.MonitorStateStartProgress)
			s.instStatus[s.localhost] = instance.Status{Avail: status.Down}
			id := uuid.New()
			do(t, s, id)
			assert.Equal(t, shuttingQueued, s.queued, "the instance is shut down, though held down")
			assert.NotEqual(t, instance.MonitorStateShutdownSuccess, s.state.State, "the instance is not said shut down on the status held")
		})
	}
}

// An instance found down in the ready period or a wait of an orchestration
// is shut down at once, as one found idle: no action runs in these states,
// so the status held is the one of the instance. Its shutdown action ran
// though, and with it the stop of the resources with no status, as an app
// with no check, a second time.
func TestAShutdownAskedInAWaitTrustsTheStatusHeld(t *testing.T) {
	for _, state := range []instance.MonitorState{
		instance.MonitorStateReady,
		instance.MonitorStateWaitChildren,
		instance.MonitorStateWaitParents,
		instance.MonitorStateWaitPriors,
		instance.MonitorStateWaitLeader,
		instance.MonitorStateWaitNonLeader,
		instance.MonitorStateWaitSyncs,
		instance.MonitorStateWaitDestination,
		instance.MonitorStateWaitFiles,
		instance.MonitorStateWaitAffinity,
	} {
		for _, avail := range []status.T{status.Down, status.StandbyDown} {
			t.Run(state.String()+" "+avail.String(), func(t *testing.T) {
				s := newShuttingTest(t, state)
				s.instStatus[s.localhost] = instance.Status{Avail: avail}
				id := uuid.New()
				s.ask(t, id)
				s.orchestrate()
				assert.Empty(t, s.queued, "nothing is left to shut down")
				published := s.lastPublished(t)
				assert.Equal(t, instance.MonitorStateShutdownSuccess, published.State)
				assert.Equal(t, id, published.OrchestrationID)
			})
		}
	}
}

// The agent of a container runs the resources of the service its host
// drives through it, as the only node of an ha object. Its host stops them
// with a command the monitor of the agent is told nothing of, then the
// container: the instance found down is readied for the ha start, and the
// stop of the agent with its system, promoted to a daemon shutdown, asks it
// in its ready period. The shutdown action ran then, and the stop of the
// resources again, after the host removed the address of the container.
func TestAShutdownOfAnInstanceItsHostStoppedDoesNotStopItAgain(t *testing.T) {
	s := newShuttingTest(t, instance.MonitorStateIdle)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s.ctx = ctx
	s.readyDuration = time.Hour
	s.state.IsLeader = true
	s.state.IsHALeader = true
	s.objStatus.Orchestrate = "ha"
	s.instConfig.Scope = []string{s.localhost}
	s.nodeMonitor[s.localhost] = node.Monitor{State: node.MonitorStateIdle}
	s.instStatus[s.localhost] = instance.Status{Avail: status.Down, Provisioned: provisioned.NotApplicable, UpdatedAt: time.Now()}
	s.objStatus.Provisioned = provisioned.NotApplicable

	s.orchestrate()
	require.Equal(t, instance.MonitorStateReady, s.state.State, "the instance its host stopped is readied for the ha start")
	require.Empty(t, s.queued)

	s.nodeMonitor[s.localhost] = node.Monitor{State: node.MonitorStateShutdownProgress}
	id := uuid.New()
	s.ask(t, id)
	s.orchestrate()
	assert.Empty(t, s.queued, "the resources the host stopped are not stopped again")
	assert.Nil(t, s.pendingCancel, "the ready period is dropped")
	published := s.lastPublished(t)
	assert.Equal(t, instance.MonitorStateShutdownSuccess, published.State)
	assert.Equal(t, id, published.OrchestrationID)
}

// The states a former shutdown left, shutdown and shutdown failed, say
// nothing of the instance now: one up since is shut down, where the one in
// state shutdown was not asked and was taken for shut down.
func TestAShutdownDoesNotTrustTheStateOfAFormerShutdown(t *testing.T) {
	for _, state := range []instance.MonitorState{instance.MonitorStateShutdownSuccess, instance.MonitorStateShutdownFailure} {
		t.Run(state.String(), func(t *testing.T) {
			s := newShuttingTest(t, state)
			s.state.LocalExpect = instance.MonitorLocalExpectNone
			id := uuid.New()
			s.ask(t, id)
			s.orchestrate()
			assert.Equal(t, shuttingQueued, s.queued)
			assert.Equal(t, id, s.state.OrchestrationID)
		})
	}
}

// A shutdown asked again to an instance still in the local expect shutdown
// of a former one, its revert lost, is taken: its id is, where the request
// changing nothing was refused, and its requester waited for an id no
// monitor carried.
func TestAShutdownAskedOverAFormerOneIsTaken(t *testing.T) {
	s := newShuttingTest(t, instance.MonitorStateIdle)
	s.ask(t, uuid.New())
	s.state.State = instance.MonitorStateShutdownFailure
	s.queued = nil

	id := uuid.New()
	s.ask(t, id)
	s.orchestrate()
	assert.Equal(t, id, s.state.OrchestrationID)
	assert.Equal(t, shuttingQueued, s.queued, "the shutdown that failed is tried again")
}

// An instance with children, as a vol used by a svc, waits for them to be
// down before it shuts down, whatever the state the shutdown found it in,
// the wait children of another orchestration included.
func TestAShutdownFromAnyStateWaitsForTheChildren(t *testing.T) {
	for _, kind := range []naming.Kind{naming.KindVol, naming.KindSvc} {
		for _, state := range []instance.MonitorState{
			instance.MonitorStateIdle,
			instance.MonitorStateWaitChildren,
			instance.MonitorStateWaitParents,
			instance.MonitorStateStartSuccess,
		} {
			t.Run(kind.String()+" "+state.String(), func(t *testing.T) {
				s := newShuttingTest(t, state)
				s.path = naming.Path{Namespace: "ns1", Kind: kind, Name: "parent"}
				child := "ns1/svc/child@" + s.localhost
				s.state.Children = map[string]status.T{child: status.Up}
				id := uuid.New()
				s.ask(t, id)
				s.orchestrate()
				require.Empty(t, s.queued, "the child is up")
				require.Equal(t, instance.MonitorStateWaitChildren, s.state.State)
				require.Equal(t, instance.MonitorStateWaitChildren, s.lastPublished(t).State)

				s.state.Children[child] = status.Down
				s.orchestrate()
				s.orchestrate()
				assert.Equal(t, shuttingQueued, s.queued)
				assert.Equal(t, id, s.state.OrchestrationID)
			})
		}
	}
}

// The revert of a shutdown that failed, as one timed out waiting for an
// action that did not end, gives back its local expect to the instance
// asked during the action, which goes on: nothing is shut down at its end.
func TestARevertedShutdownLeavesTheActionRunning(t *testing.T) {
	s := newShuttingTest(t, instance.MonitorStateStartProgress)
	id := uuid.New()
	s.ask(t, id)
	revertShutdown(t, s.Manager, id)
	assert.Equal(t, instance.MonitorLocalExpectStarted, s.state.LocalExpect)
	assert.Equal(t, uuid.Nil, s.state.OrchestrationID)
	assert.Equal(t, instance.MonitorStateStartProgress, s.state.State)

	s.nodeMonitor[s.localhost] = node.Monitor{State: node.MonitorStateShutdownFailure}
	s.onProgressInstanceMonitor(&msgbus.ProgressInstanceMonitor{Path: s.path, Node: s.localhost, State: instance.MonitorStateIdle})
	s.orchestrate()
	assert.Empty(t, s.queued)
	assert.Equal(t, instance.MonitorStateIdle, s.state.State)
}

// The global expect a peer accepted while the instance shuts down with its
// node is adopted, for the peers to see it converged, and to run once a
// shutdown that failed is reverted, but neither its id nor the reset of the
// state to idle: the instance took the id of the peer under its shutdown
// action, whose end the requester of the shutdown, counting the monitors
// carrying its id, never saw.
func TestAShutdownKeepsItsIDWhenAPeerAcceptsAnOrchestration(t *testing.T) {
	s := newShuttingTest(t, instance.MonitorStateIdle)
	s.scopeNodes = []string{s.localhost, "node2"}
	id := uuid.New()
	s.ask(t, id)
	s.state.State = instance.MonitorStateShutdownProgress
	stamp := time.Now()
	s.instMonitor["node2"] = instance.Monitor{
		State:                 instance.MonitorStateIdle,
		GlobalExpect:          instance.MonitorGlobalExpectStopped,
		GlobalExpectUpdatedAt: stamp,
		OrchestrationID:       uuid.New(),
	}
	s.pub.msgs = nil
	s.convergeGlobalExpectFromRemote()
	assert.Equal(t, id, s.state.OrchestrationID, "the id of the shutdown is kept")
	assert.Equal(t, instance.MonitorStateShutdownProgress, s.state.State, "the state of the shutdown action is kept")
	assert.Equal(t, instance.MonitorGlobalExpectStopped, s.state.GlobalExpect)
	assert.True(t, s.state.GlobalExpectUpdatedAt.Equal(stamp))
	assert.True(t, s.isConvergedGlobalExpect())
	for _, i := range s.pub.msgs {
		_, ok := i.(*msgbus.ObjectOrchestrationEnd)
		assert.False(t, ok, "the shutdown is not announced ended")
	}

	s.needOrchestrate(cmdOrchestrate{state: instance.MonitorStateShutdownProgress, newState: instance.MonitorStateShutdownSuccess})
	published := s.lastPublished(t)
	assert.Equal(t, instance.MonitorStateShutdownSuccess, published.State)
	assert.Equal(t, id, published.OrchestrationID)
}

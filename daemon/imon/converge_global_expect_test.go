package imon

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/util/plog"
)

// A peer running a later version may hold a global expect this agent has no
// name for. Adopting it, this node would never end its part of an
// orchestration it can not run, and the peers would wait for it for good, so
// it is left alone.
func TestConvergeGlobalExpectIgnoresAnUnknownOne(t *testing.T) {
	now := time.Now()
	m := &Manager{
		state: instance.Monitor{GlobalExpect: instance.MonitorGlobalExpectNone, GlobalExpectUpdatedAt: now.Add(-time.Minute)},
		instMonitor: map[string]instance.Monitor{
			"n2": {GlobalExpect: instance.MonitorGlobalExpectUnknown, GlobalExpectUpdatedAt: now},
		},
	}
	m.convergeGlobalExpectFromRemote()
	assert.False(t, m.change)
	assert.Equal(t, instance.MonitorGlobalExpectNone, m.state.GlobalExpect)
}

// A peer whose instance a purge already deleted has no instance monitor any
// more, and never will: an abort does not wait for it, as the purge did not,
// while another orchestration still waits for the monitor of a peer node up.
func TestAnAbortDoesNotWaitForTheMonitorOfADeletedPeerInstance(t *testing.T) {
	now := time.Now()
	newManager := func(globalExpect instance.MonitorGlobalExpect) *Manager {
		return &Manager{
			localhost:   "n1",
			scopeNodes:  []string{"n1", "n2"},
			instMonitor: map[string]instance.Monitor{},
			nodeMonitor: map[string]node.Monitor{"n2": {}},
			instConfig:  instance.Config{UpdatedAt: now.Add(-time.Hour)},
			state:       instance.Monitor{GlobalExpect: globalExpect, GlobalExpectUpdatedAt: now},
			log:         plog.NewDefaultLogger(),
		}
	}
	assert.True(t, newManager(instance.MonitorGlobalExpectAborted).isConvergedGlobalExpect())
	assert.True(t, newManager(instance.MonitorGlobalExpectPurged).isConvergedGlobalExpect())
	assert.False(t, newManager(instance.MonitorGlobalExpectStarted).isConvergedGlobalExpect())
}

// An orchestration does not wait for the monitor of a node in maintenance
// or shutting down to adopt it: a forced unprovision with a node in
// maintenance waited for it for good. A node starting is waited for.
func TestConvergedWithoutANodeInMaintenance(t *testing.T) {
	now := time.Now()
	m := &Manager{
		localhost:   "n1",
		scopeNodes:  []string{"n1", "n3"},
		instMonitor: map[string]instance.Monitor{},
		nodeMonitor: map[string]node.Monitor{"n3": {State: node.MonitorStateIdle}},
		instConfig:  instance.Config{UpdatedAt: now.Add(-time.Hour)},
		state:       instance.Monitor{GlobalExpect: instance.MonitorGlobalExpectUnprovisioned, GlobalExpectUpdatedAt: now},
		log:         plog.NewDefaultLogger(),
	}
	assert.False(t, m.isConvergedGlobalExpect(), "n3 up has not adopted it yet")
	m.nodeMonitor["n3"] = node.Monitor{State: node.MonitorStateMaintenance}
	assert.True(t, m.isConvergedGlobalExpect())
	m.nodeMonitor["n3"] = node.Monitor{State: node.MonitorStateInit}
	assert.False(t, m.isConvergedGlobalExpect(), "n3 starting adopts it as its monitor starts")
}

// The id a daemon shutdown names the local expect of the instances of its
// node with is no global expect orchestration: two nodes shutting down close
// together, their global expects stamped the same, do not order them by
// these ids. The instances of the node of the greater id waited for the peer,
// until its data was dropped, and were not shut down when the node was
// killed before; the ones of the node of the lower id adopted the id of the
// peer, back to idle under their shutdown action.
func TestAShutdownIsNotOrderedWithTheShutdownOfAPeer(t *testing.T) {
	low := uuid.MustParse("00000000-0000-0000-0000-000000000001")
	high := uuid.MustParse("00000000-0000-0000-0000-000000000002")
	stamps := map[string]time.Time{
		"no global expect since the daemons started": {},
		"the same last global expect":                time.Now().Add(-time.Hour),
	}
	for name, stamp := range stamps {
		for _, ids := range [][2]uuid.UUID{{high, low}, {low, high}} {
			m := &Manager{
				localhost:  "n1",
				scopeNodes: []string{"n1", "n2"},
				instMonitor: map[string]instance.Monitor{
					"n2": {
						GlobalExpect:          instance.MonitorGlobalExpectNone,
						GlobalExpectUpdatedAt: stamp,
						LocalExpect:           instance.MonitorLocalExpectShutdown,
						OrchestrationID:       ids[1],
						State:                 instance.MonitorStateShutdownSuccess,
					},
				},
				nodeMonitor: map[string]node.Monitor{"n2": {State: node.MonitorStateShutdownSuccess}},
				instConfig:  instance.Config{UpdatedAt: time.Now().Add(-2 * time.Hour)},
				state: instance.Monitor{
					GlobalExpect:          instance.MonitorGlobalExpectNone,
					GlobalExpectUpdatedAt: stamp,
					LocalExpect:           instance.MonitorLocalExpectShutdown,
					OrchestrationID:       ids[0],
					State:                 instance.MonitorStateShutdownProgress,
				},
				log: plog.NewDefaultLogger(),
			}
			assert.True(t, m.isConvergedGlobalExpect(), "%s: the peer shutting down is not waited for", name)
			m.convergeGlobalExpectFromRemote()
			assert.False(t, m.change, "%s: nothing is adopted from the peer shutting down", name)
			assert.Equal(t, ids[0], m.state.OrchestrationID, name)
			assert.Equal(t, instance.MonitorStateShutdownProgress, m.state.State, name)
		}
	}
}

// An orchestration ends without a peer shutting down: the id the peer holds
// is the one of its daemon shutdown, which it never says done, and waited
// for it held the orchestration of the node until the data of the peer was
// dropped. A peer still running the orchestration is waited for.
func TestAnOrchestrationEndsWithoutAPeerShuttingDown(t *testing.T) {
	m := newTestManager(&pubSpy{})
	m.waitConvergedOrchestrationMsg = make(map[string]string)
	m.scopeNodes = []string{"node1", "node2"}
	running := uuid.New()
	m.state.GlobalExpect = instance.MonitorGlobalExpectStarted
	m.state.OrchestrationID = running
	m.state.OrchestrationIsDone = true
	m.instMonitor["node2"] = instance.Monitor{
		LocalExpect:     instance.MonitorLocalExpectShutdown,
		OrchestrationID: uuid.New(),
		State:           instance.MonitorStateShutdownProgress,
	}
	assert.True(t, m.orchestrationIsDoneOnAll(), "the peer shutting down is not waited for")
	assert.True(t, m.orchestrationIsDoneOnPeers(), "the peer shutting down is not waited for")

	m.instMonitor["node2"] = instance.Monitor{
		GlobalExpect:    instance.MonitorGlobalExpectStarted,
		OrchestrationID: running,
		State:           instance.MonitorStateStartProgress,
	}
	assert.False(t, m.orchestrationIsDoneOnAll(), "the peer running the orchestration is waited for")
	assert.False(t, m.orchestrationIsDoneOnPeers(), "the peer running the orchestration is waited for")
}

package session

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	node2 "github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/pubsub"
	"github.com/opensvc/om3/v3/util/xsession"
)

func newSessionID(u uuid.UUID) xsession.ID       { return xsession.NewSessionID(u) }
func newOrchestrationID(u uuid.UUID) xsession.ID { return xsession.NewOrchestrationID(u) }
func newExecID(u uuid.UUID) xsession.ID          { return xsession.NewExecID(u) }

// The start instant is the publisher's, not the instant the bus was heard:
// the exec store must not put the delivery latency between the two ends.
func TestTheStartInstantComesFromTheMessage(t *testing.T) {
	reset()
	m := &Manager{}
	id := uuid.New()
	startedAt := time.Now().Add(-time.Hour)

	m.handle(&msgbus.Exec{SessionID: newSessionID(id), ExecID: newExecID(id), StartedAt: startedAt})
	s, ok := firstExecOfSession(id.String())
	require.True(t, ok)
	assert.Equal(t, startedAt, s.StartedAt, "an hour ago, not now")

	m.handle(&msgbus.ExecSuccess{SessionID: newSessionID(id), ExecID: newExecID(id), Duration: time.Minute})
	s, _ = firstExecOfSession(id.String())
	require.NotNil(t, s.EndedAt)
	assert.Equal(t, startedAt.Add(time.Minute), *s.EndedAt)
}

// An exec and its outcome make one session, and the object it acts on is read
// from the label the message carries it in.
func TestAnExecAndItsOutcomeMakeOneSession(t *testing.T) {
	reset()
	m := &Manager{}
	id := uuid.New()

	m.handle(&msgbus.Exec{
		Msg:       pubsub.Msg{Labels: pubsub.Labels{"path": "test/svc/s1"}},
		Command:   "om test/svc/s1 instance start",
		Node:      "n1",
		Origin:    "api",
		SessionID: newSessionID(id),
		ExecID:    newExecID(id),
	})
	s, ok := firstExecOfSession(id.String())
	require.True(t, ok)
	assert.Equal(t, StateRunning, s.State)
	assert.Equal(t, "test/svc/s1", s.Path, "the path comes from the label")
	assert.Equal(t, "api", s.Origin)

	m.handle(&msgbus.ExecSuccess{SessionID: newSessionID(id), ExecID: newExecID(id), Duration: 2 * time.Second})
	s, _ = firstExecOfSession(id.String())
	assert.Equal(t, StateSucceeded, s.State)
	require.NotNil(t, s.EndedAt)
	assert.Equal(t, 2*time.Second, s.EndedAt.Sub(s.StartedAt))
}

func TestAFailedExecKeepsWhatFailed(t *testing.T) {
	reset()
	m := &Manager{}
	id := uuid.New()

	m.handle(&msgbus.Exec{SessionID: newSessionID(id), ExecID: newExecID(id)})
	m.handle(&msgbus.ExecFailed{SessionID: newSessionID(id), ExecID: newExecID(id), ErrS: "exit code 1", Duration: time.Second})

	s, _ := firstExecOfSession(id.String())
	assert.Equal(t, StateFailed, s.State)
	assert.Equal(t, "exit code 1", s.Error)
}

// A session run under an orchestration is found by that orchestration's id,
// which is how a client that submitted an orchestrated action follows it.
func TestASessionOfAnOrchestrationIsFoundByIt(t *testing.T) {
	reset()
	m := &Manager{}
	orchestrationID := uuid.New()
	first, second := uuid.New(), uuid.New()

	m.handle(&msgbus.ObjectOrchestrationAccepted{
		ID:   orchestrationID.String(),
		Node: "n1",
		Path: naming.Path{Name: "s1", Kind: naming.KindSvc},
	})
	m.handle(&msgbus.Exec{SessionID: newSessionID(first), ExecID: newExecID(first), OrchestrationID: newOrchestrationID(orchestrationID)})
	m.handle(&msgbus.Exec{SessionID: newSessionID(second), ExecID: newExecID(second), OrchestrationID: newOrchestrationID(orchestrationID)})
	m.handle(&msgbus.Exec{SessionID: newSessionID(uuid.New())})

	l := ListExecs(Filter{OrchestrationID: orchestrationID.String()})
	assert.Len(t, l, 2, "the sessions of the orchestration, and no other")

	o, ok := GetOrchestration(orchestrationID.String())
	require.True(t, ok)
	assert.Equal(t, StateRunning, o.State)

	m.handle(&msgbus.ObjectOrchestrationEnd{ID: orchestrationID.String()})
	o, _ = GetOrchestration(orchestrationID.String())
	assert.Equal(t, StateSucceeded, o.State)
}

// An action that is a step of nothing says so. The id an exec carries for its
// own logs is a fresh one when there is no orchestration, and reporting it
// would claim membership of an orchestration that never existed.
func TestAnExecOutsideAnOrchestrationClaimsNone(t *testing.T) {
	reset()
	m := &Manager{}
	id := uuid.New()

	m.handle(&msgbus.Exec{SessionID: newSessionID(id), ExecID: newExecID(id)})

	s, _ := firstExecOfSession(id.String())
	assert.Equal(t, "", s.OrchestrationID)
	assert.Len(t, ListExecs(Filter{OrchestrationID: uuid.New().String()}), 0)
}

func TestAnAbortedAndARefusedOrchestration(t *testing.T) {
	reset()
	m := &Manager{}
	aborted, refused := uuid.New(), uuid.New()

	m.handle(&msgbus.ObjectOrchestrationAccepted{ID: aborted.String()})
	m.handle(&msgbus.ObjectOrchestrationEnd{ID: aborted.String(), Aborted: true})
	o, _ := GetOrchestration(aborted.String())
	assert.Equal(t, StateAborted, o.State)

	m.handle(&msgbus.ObjectOrchestrationRefused{ID: refused.String(), Reason: "node is frozen"})
	o, _ = GetOrchestration(refused.String())
	assert.Equal(t, StateRefused, o.State)
	assert.Equal(t, "node is frozen", o.Error)
}

// Every node holds the instance monitor of every node, so a node that
// accepted nothing can still answer for an orchestration: the monitors
// carrying its id are what says it is running, and their dropping it is what
// says it is over.
func TestAnOrchestrationIsKnownFromTheMonitorsAlone(t *testing.T) {
	reset()
	m := &Manager{}
	id := uuid.New()
	at := time.Now().Add(-time.Minute)

	mon := func(node string, orchestrationID uuid.UUID) *msgbus.InstanceMonitorUpdated {
		return &msgbus.InstanceMonitorUpdated{
			Path: naming.Path{Name: "s1", Kind: naming.KindSvc},
			Node: node,
			Value: instance.Monitor{
				OrchestrationID:       orchestrationID,
				GlobalExpect:          instance.MonitorGlobalExpectStarted,
				GlobalExpectUpdatedAt: at,
			},
		}
	}

	m.handle(mon("n1", id))
	m.handle(mon("n2", id))

	o, ok := GetOrchestration(id.String())
	require.True(t, ok, "no node accepted it here, and it is known all the same")
	assert.Equal(t, StateRunning, o.State)
	assert.Equal(t, "s1", o.Path)
	assert.Equal(t, at, o.StartedAt, "the start is the one every node agrees on")

	// One node reaching it is not the end of it.
	m.handle(mon("n1", uuid.Nil))
	o, _ = GetOrchestration(id.String())
	assert.Equal(t, StateRunning, o.State, "a node still carries it")

	// The last one is.
	m.handle(mon("n2", uuid.Nil))
	o, _ = GetOrchestration(id.String())
	assert.Equal(t, StateSucceeded, o.State)
	require.NotNil(t, o.EndedAt)
}

// A monitor naming no orchestration must not invent one.
func TestAMonitorWithoutAnOrchestrationRecordsNone(t *testing.T) {
	reset()
	m := &Manager{}
	m.handle(&msgbus.InstanceMonitorUpdated{
		Path:  naming.Path{Name: "s1", Kind: naming.KindSvc},
		Node:  "n1",
		Value: instance.Monitor{OrchestrationID: uuid.Nil},
	})
	assert.Len(t, ListOrchestrations(Filter{}), 0)
}

// How an orchestration ended is known only where the outcome was published,
// and the monitors falling silent must not overwrite it with a success.
func TestTheMonitorsDoNotOverwriteAKnownOutcome(t *testing.T) {
	reset()
	m := &Manager{}
	id := uuid.New()
	mon := func(orchestrationID uuid.UUID) *msgbus.InstanceMonitorUpdated {
		return &msgbus.InstanceMonitorUpdated{
			Path:  naming.Path{Name: "s1", Kind: naming.KindSvc},
			Node:  "n1",
			Value: instance.Monitor{OrchestrationID: orchestrationID},
		}
	}
	m.handle(mon(id))
	m.handle(&msgbus.ObjectOrchestrationEnd{ID: id.String(), Aborted: true})
	m.handle(mon(uuid.Nil))

	o, _ := GetOrchestration(id.String())
	assert.Equal(t, StateAborted, o.State, "aborted, not succeeded")
}

// The node of an orchestration is the one that accepted it, which only the
// acceptance says. Every node of the object names the id in its monitor, so
// naming one from a monitor would make the field mean whichever node this
// daemon happened to hear from first.
func TestOnlyTheAcceptanceNamesTheAcceptingNode(t *testing.T) {
	reset()
	m := &Manager{}
	id := uuid.New()

	m.handle(&msgbus.InstanceMonitorUpdated{
		Path:  naming.Path{Name: "s1", Kind: naming.KindSvc},
		Node:  "n2",
		Value: instance.Monitor{OrchestrationID: id},
	})
	o, _ := GetOrchestration(id.String())
	assert.Equal(t, "", o.Node, "a monitor says the node is in it, not that it accepted it")

	m.handle(&msgbus.ObjectOrchestrationAccepted{
		ID:   id.String(),
		Node: "n1",
		Path: naming.Path{Name: "s1", Kind: naming.KindSvc},
	})
	o, _ = GetOrchestration(id.String())
	assert.Equal(t, "n1", o.Node)
}

// A node orchestration is the same thing of a node rather than of an object.
// Its monitor reaches every node the same way, so every node answers for it,
// and it is recorded with no object, which is what says it is of the node.
func TestANodeOrchestrationIsKnownFromTheNodeMonitors(t *testing.T) {
	reset()
	m := &Manager{}
	id := uuid.New()

	mon := func(node string, orchestrationID uuid.UUID) *msgbus.NodeMonitorUpdated {
		return &msgbus.NodeMonitorUpdated{
			Node:  node,
			Value: node2.Monitor{OrchestrationID: orchestrationID, GlobalExpect: node2.MonitorGlobalExpectFrozen},
		}
	}
	m.handle(mon("n1", id))
	m.handle(mon("n2", id))

	o, ok := GetOrchestration(id.String())
	require.True(t, ok)
	assert.Equal(t, StateRunning, o.State)
	assert.Equal(t, "", o.Path, "no object: it is of the node")

	m.handle(mon("n1", uuid.Nil))
	o, _ = GetOrchestration(id.String())
	assert.Equal(t, StateRunning, o.State, "a node still carries it")
	m.handle(mon("n2", uuid.Nil))
	o, _ = GetOrchestration(id.String())
	assert.Equal(t, StateSucceeded, o.State)
}

// A target state asked of the nodes is an orchestration of the same kind as
// one asked of an object, run by nmon rather than imon. It is recorded with no
// object, which is what says it is of the node.
func TestANodeOrchestrationIsAcceptedAndEnded(t *testing.T) {
	reset()
	m := &Manager{}
	id := uuid.New()

	m.handle(&msgbus.NodeOrchestrationAccepted{
		Node:   "n1",
		ID:     id.String(),
		Expect: "frozen",
	})
	o, ok := GetOrchestration(id.String())
	require.True(t, ok)
	assert.Equal(t, StateRunning, o.State)
	assert.Equal(t, "n1", o.Node, "the node that accepted it")
	assert.Equal(t, "", o.Path, "no object: it is of the node")
	assert.Equal(t, "frozen", o.Expect)

	m.handle(&msgbus.NodeOrchestrationEnd{Node: "n1", ID: id.String()})
	o, _ = GetOrchestration(id.String())
	assert.Equal(t, StateSucceeded, o.State)
}

// An orchestration a newer one displaced ended all the same, and aborted is
// how it ended.
func TestADisplacedNodeOrchestrationEndsAborted(t *testing.T) {
	reset()
	m := &Manager{}
	id := uuid.New()

	m.handle(&msgbus.NodeOrchestrationAccepted{Node: "n1", ID: id.String()})
	m.handle(&msgbus.NodeOrchestrationEnd{Node: "n1", ID: id.String(), Aborted: true})
	o, _ := GetOrchestration(id.String())
	assert.Equal(t, StateAborted, o.State)
}

// A global expect the monitor would not take on is answered, so a client
// polling the id it was handed is not left waiting for an orchestration that
// never started.
func TestARefusedNodeOrchestrationSaysWhy(t *testing.T) {
	reset()
	m := &Manager{}
	id := uuid.New()

	m.handle(&msgbus.NodeOrchestrationRefused{
		Node:   "n1",
		ID:     id.String(),
		Reason: "node n2 state is freezing",
	})
	o, ok := GetOrchestration(id.String())
	require.True(t, ok)
	assert.Equal(t, StateRefused, o.State)
	assert.Equal(t, "node n2 state is freezing", o.Error)
}

// A node is asked to freeze by a global expect and to drain by a local one, so
// reading only the global one reported a drain as targeting "none".
func TestANodeDrainIsReportedAsWhatItIsFor(t *testing.T) {
	reset()
	m := &Manager{}
	id := uuid.New()

	m.handle(&msgbus.NodeMonitorUpdated{
		Node: "n1",
		Value: node2.Monitor{
			OrchestrationID: id,
			LocalExpect:     node2.MonitorLocalExpectDrained,
		},
	})
	o, ok := GetOrchestration(id.String())
	require.True(t, ok)
	assert.Equal(t, "drained", o.Expect)
}

// A delete or a purge takes the object away, so the monitors that named the
// orchestration are deleted rather than reporting back at rest. Without the
// deletion being read as the node leaving, the orchestration is left running
// for good on every node but the one that accepted it, which hears the end
// from its own object monitor.
func TestAnOrchestrationEndsWhenTheObjectItDeletedIsGone(t *testing.T) {
	reset()
	m := &Manager{}
	id := uuid.New()
	p := naming.Path{Name: "s1", Kind: naming.KindSvc}

	mon := func(node string) *msgbus.InstanceMonitorUpdated {
		return &msgbus.InstanceMonitorUpdated{
			Path:  p,
			Node:  node,
			Value: instance.Monitor{OrchestrationID: id, GlobalExpect: instance.MonitorGlobalExpectDeleted},
		}
	}
	m.handle(mon("n1"))
	m.handle(mon("n2"))

	o, ok := GetOrchestration(id.String())
	require.True(t, ok)
	assert.Equal(t, StateRunning, o.State)

	m.handle(&msgbus.InstanceMonitorDeleted{Path: p, Node: "n1"})
	o, _ = GetOrchestration(id.String())
	assert.Equal(t, StateRunning, o.State, "a node still carries it")

	m.handle(&msgbus.InstanceMonitorDeleted{Path: p, Node: "n2"})
	o, _ = GetOrchestration(id.String())
	assert.Equal(t, StateSucceeded, o.State)
}

// A node monitor goes away when the node leaves the cluster, and a node that
// left is out of the orchestration it was running.
func TestANodeOrchestrationEndsWhenTheNodesRunningItAreGone(t *testing.T) {
	reset()
	m := &Manager{}
	id := uuid.New()

	m.handle(&msgbus.NodeMonitorUpdated{
		Node:  "n1",
		Value: node2.Monitor{OrchestrationID: id, GlobalExpect: node2.MonitorGlobalExpectFrozen},
	})
	o, ok := GetOrchestration(id.String())
	require.True(t, ok)
	assert.Equal(t, StateRunning, o.State)

	m.handle(&msgbus.NodeMonitorDeleted{Node: "n1"})
	o, _ = GetOrchestration(id.String())
	assert.Equal(t, StateSucceeded, o.State)
}

// A node drops the id of a purge before its instance monitor is deleted, and
// the purge is over only once the monitors are: a client told it ended finds
// no trace of the object, as a create of the same name refused while the
// daemon still knows an instance.
func TestAPurgeEndsWhenTheMonitorsAreDeletedNotWhenTheyDropIt(t *testing.T) {
	reset()
	m := &Manager{}
	id := uuid.New()
	p := naming.Path{Name: "s1", Kind: naming.KindSvc}
	mon := func(node string, orchestrationID uuid.UUID, state instance.MonitorState) *msgbus.InstanceMonitorUpdated {
		return &msgbus.InstanceMonitorUpdated{
			Path:  p,
			Node:  node,
			Value: instance.Monitor{OrchestrationID: orchestrationID, GlobalExpect: instance.MonitorGlobalExpectPurged, State: state},
		}
	}
	m.handle(mon("n1", id, instance.MonitorStateIdle))
	m.handle(mon("n2", id, instance.MonitorStateIdle))
	m.handle(mon("n1", uuid.Nil, instance.MonitorStateIdle))
	m.handle(mon("n2", uuid.Nil, instance.MonitorStateIdle))
	o, _ := GetOrchestration(id.String())
	assert.Equal(t, StateRunning, o.State, "the monitors dropped the id, and still exist")

	m.handle(&msgbus.InstanceMonitorDeleted{Path: p, Node: "n1"})
	o, _ = GetOrchestration(id.String())
	assert.Equal(t, StateRunning, o.State, "n2 still knows its instance")

	m.handle(&msgbus.InstanceMonitorDeleted{Path: p, Node: "n2"})
	o, _ = GetOrchestration(id.String())
	assert.Equal(t, StateSucceeded, o.State)
}

// A purge failing on a node leaves its instance there, and ends at once.
func TestAPurgeFailingOnANodeEndsFailed(t *testing.T) {
	reset()
	m := &Manager{}
	id := uuid.New()
	p := naming.Path{Name: "s1", Kind: naming.KindSvc}
	m.handle(&msgbus.InstanceMonitorUpdated{Path: p, Node: "n1", Value: instance.Monitor{OrchestrationID: id, GlobalExpect: instance.MonitorGlobalExpectPurged}})
	m.handle(&msgbus.InstanceMonitorUpdated{Path: p, Node: "n1", Value: instance.Monitor{State: instance.MonitorStatePurgeFailed}})
	o, _ := GetOrchestration(id.String())
	assert.Equal(t, StateFailed, o.State)
}

// An instance whose monitor names a new orchestration after dropping the id
// of a delete lives on: it is out of the delete.
func TestAMonitorTakingANewOrchestrationLeavesTheDelete(t *testing.T) {
	reset()
	m := &Manager{}
	id, next := uuid.New(), uuid.New()
	p := naming.Path{Name: "s1", Kind: naming.KindSvc}
	m.handle(&msgbus.InstanceMonitorUpdated{Path: p, Node: "n1", Value: instance.Monitor{OrchestrationID: id, GlobalExpect: instance.MonitorGlobalExpectDeleted}})
	m.handle(&msgbus.InstanceMonitorUpdated{Path: p, Node: "n1", Value: instance.Monitor{}})
	m.handle(&msgbus.InstanceMonitorUpdated{Path: p, Node: "n1", Value: instance.Monitor{OrchestrationID: next, GlobalExpect: instance.MonitorGlobalExpectStarted}})
	o, _ := GetOrchestration(id.String())
	assert.Equal(t, StateSucceeded, o.State)
	o, _ = GetOrchestration(next.String())
	assert.Equal(t, StateRunning, o.State)
}

// An abort runs no action: the failure an instance holds as its monitor drops
// the id of the abort is the one of the orchestration aborted, or of one that
// ended before it, which an abort with nothing to abort leaves in place. The
// monitor drops the id before the node that accepted the abort announces its
// end, as these messages are published: the abort ended failed in between,
// and its requester, woken then, was told the purge failed of the purge
// before it (qatests 308.02.1).
func TestAnAbortDoesNotEndOnTheFailureAnInstanceHolds(t *testing.T) {
	reset()
	m := &Manager{}
	id := uuid.New()
	p := naming.Path{Kind: naming.KindSvc, Name: "obj"}
	held := instance.MonitorStatePurgeFailed

	m.handle(&msgbus.ObjectOrchestrationAccepted{Path: p, Node: "n1", ID: id.String(), GlobalExpect: instance.MonitorGlobalExpectAborted})
	m.handle(&msgbus.InstanceMonitorUpdated{Path: p, Node: "n1", Value: instance.Monitor{OrchestrationID: id, OrchestrationIsDone: true, GlobalExpect: instance.MonitorGlobalExpectAborted, State: held}})
	m.handle(&msgbus.InstanceMonitorUpdated{Path: p, Node: "n1", Value: instance.Monitor{GlobalExpect: instance.MonitorGlobalExpectNone, State: held}})
	o, ok := GetOrchestration(id.String())
	require.True(t, ok)
	assert.NotEqual(t, StateFailed, o.State, "the failure is not one of the abort")
	assert.Empty(t, o.Error)

	m.handle(&msgbus.ObjectOrchestrationEnd{Path: p, Node: "n1", ID: id.String(), GlobalExpect: instance.MonitorGlobalExpectAborted})
	o, _ = GetOrchestration(id.String())
	assert.Equal(t, StateSucceeded, o.State)

	// A node that did not accept the abort knows it from the monitors alone.
	reset()
	m.handle(&msgbus.InstanceMonitorUpdated{Path: p, Node: "n1", Value: instance.Monitor{OrchestrationID: id, OrchestrationIsDone: true, GlobalExpect: instance.MonitorGlobalExpectAborted, State: held}})
	m.handle(&msgbus.InstanceMonitorUpdated{Path: p, Node: "n1", Value: instance.Monitor{GlobalExpect: instance.MonitorGlobalExpectNone, State: held}})
	o, ok = GetOrchestration(id.String())
	require.True(t, ok)
	assert.Equal(t, StateSucceeded, o.State)
	assert.Empty(t, o.Error)
}

// An abort of the nodes ends failed on the failure state a node drops its id
// with: the node monitor counts it in its verdict, as a drain failing as it
// is aborted, where the instance monitor does not. A node that did not accept
// the abort gets no end, and knows it failed from that state alone.
func TestANodeAbortEndsOnTheFailureANodeHolds(t *testing.T) {
	reset()
	m := &Manager{}
	id := uuid.New()

	m.handle(&msgbus.NodeMonitorUpdated{Node: "n1", Value: node2.Monitor{OrchestrationID: id, GlobalExpect: node2.MonitorGlobalExpectAborted, State: node2.MonitorStateDrainProgress}})
	o, ok := GetOrchestration(id.String())
	require.True(t, ok)
	assert.Equal(t, "aborted", o.Expect)
	assert.Equal(t, "", o.Path)

	m.handle(&msgbus.NodeMonitorUpdated{Node: "n1", Value: node2.Monitor{GlobalExpect: node2.MonitorGlobalExpectNone, State: node2.MonitorStateDrainFailure}})
	o, _ = GetOrchestration(id.String())
	assert.Equal(t, StateFailed, o.State)
	assert.Equal(t, "drain failed on n1", o.Error)
}

// A refused orchestration says what was asked, as an accepted one does.
func TestARefusedOrchestrationSaysWhatWasAsked(t *testing.T) {
	reset()
	m := &Manager{}
	id := uuid.New()
	globalExpect := instance.MonitorGlobalExpectStopped
	m.handle(&msgbus.ObjectOrchestrationRefused{ID: id.String(), Reason: "node is frozen", GlobalExpect: &globalExpect})
	o, _ := GetOrchestration(id.String())
	assert.Equal(t, StateRefused, o.State)
	assert.Equal(t, "stopped", o.Expect)
}

// The failure an instance ended on carries the reason its monitor tells, as
// the hard affinity a wait gave up on, for the client waiting for the
// orchestration to print it.
func TestInstanceFailureCarriesTheReason(t *testing.T) {
	assert.Equal(t, "", instanceFailure("n1", instance.MonitorStateIdle, "stale"))
	assert.Equal(t, "start failed on n1", instanceFailure("n1", instance.MonitorStateStartFailure, ""))
	assert.Equal(t, "wait affinity failed on n1: hard affinity c1/svc/p: start failed on n2",
		instanceFailure("n1", instance.MonitorStateWaitAffinityFailure, "hard affinity c1/svc/p: start failed on n2"))
}

package imon

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/provisioned"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/daemon/msgbus"
)

// The daemon shutdown of a node waits for the instances of the children on
// this node only, as in v2. A relation to a whole object reads the avail
// status of the object, up while an instance is up on a peer: the shutdown
// waited for it until its duration failed it, a child with no instance here
// included. The instance on another node a relation names is not waited for
// either.
func TestAShutdownWaitsNotForTheChildrenOnThePeers(t *testing.T) {
	child := naming.Path{Namespace: "ns1", Kind: naming.KindSvc, Name: "child"}
	for name, tc := range map[string]struct {
		relation string
		// local is the avail status of the instance of the child on the
		// node shutting down, undef for none.
		local status.T
		waits bool
	}{
		"whole object, no local instance":   {relation: child.String(), local: status.Undef},
		"whole object, local instance down": {relation: child.String(), local: status.Down},
		"whole object, local instance up":   {relation: child.String(), local: status.Up, waits: true},
		"instance on another node":          {relation: child.String() + "@node2", local: status.Up},
	} {
		t.Run(name, func(t *testing.T) {
			s := newShuttingTest(t, instance.MonitorStateIdle)
			s.path = naming.Path{Namespace: "ns1", Kind: naming.KindSvc, Name: "parent"}
			// The child is up on node2, and so is the object.
			s.state.Children = map[string]status.T{tc.relation: status.Up}
			instance.StatusData.Set(child, "node2", &instance.Status{Avail: status.Up})
			t.Cleanup(func() { instance.StatusData.Unset(child, "node2") })
			if tc.local != status.Undef {
				instance.StatusData.Set(child, s.localhost, &instance.Status{Avail: tc.local})
				t.Cleanup(func() { instance.StatusData.Unset(child, s.localhost) })
			}
			s.ask(t, uuid.New())
			s.orchestrate()
			if tc.waits {
				assert.Empty(t, s.queued, "the local instance of the child is up")
				assert.Equal(t, instance.MonitorStateWaitChildren, s.state.State)
			} else {
				assert.Equal(t, shuttingQueued, s.queued, "no local instance of the child is up")
			}
		})
	}
}

// The local instance of a child going down while another one stays up on a
// peer leaves the avail status of the child object as it was: the update of
// the object its local instance makes is what has the shutdown waiting for it
// go on, one a peer makes changes nothing here.
func TestAShutdownGoesOnWhenTheLocalChildInstanceIsDown(t *testing.T) {
	child := naming.Path{Namespace: "ns1", Kind: naming.KindSvc, Name: "child"}
	s := newShuttingTest(t, instance.MonitorStateIdle)
	s.path = naming.Path{Namespace: "ns1", Kind: naming.KindSvc, Name: "parent"}
	s.state.Children = map[string]status.T{child.String(): status.Up}
	instance.StatusData.Set(child, "node2", &instance.Status{Avail: status.Up})
	instance.StatusData.Set(child, s.localhost, &instance.Status{Avail: status.Up})
	t.Cleanup(func() {
		instance.StatusData.Unset(child, "node2")
		instance.StatusData.Unset(child, s.localhost)
	})
	s.ask(t, uuid.New())
	s.orchestrate()
	require.Equal(t, instance.MonitorStateWaitChildren, s.state.State)
	s.delayOrchestrateEnabled = false

	objectUpdatedBy := func(node string) *msgbus.ObjectStatusUpdated {
		return &msgbus.ObjectStatusUpdated{
			Path:  child,
			Node:  s.localhost,
			Value: object.Status{ActorStatus: &object.ActorStatus{Avail: status.Up}},
			SrcEv: &msgbus.InstanceStatusUpdated{Path: child, Node: node},
		}
	}
	s.onObjectStatusUpdated(objectUpdatedBy("node2"))
	assert.False(t, s.delayOrchestrateEnabled, "an update from a peer orchestrates nothing")

	instance.StatusData.Set(child, s.localhost, &instance.Status{Avail: status.Down})
	s.onObjectStatusUpdated(objectUpdatedBy(s.localhost))
	require.True(t, s.delayOrchestrateEnabled, "the update from the local instance orchestrates again")
	s.orchestrate()
	s.orchestrate()
	assert.Equal(t, shuttingQueued, s.queued)
}

// A shutdown dropping a purge stops the instance: the child instance down and
// still provisioned, which the purge waited for, does not hold it.
func TestAShutdownWaitsNotForTheTeardownOfTheChildren(t *testing.T) {
	child := naming.Path{Namespace: "ns1", Kind: naming.KindSvc, Name: "child"}
	s := newShuttingTest(t, instance.MonitorStateWaitChildren)
	s.path = naming.Path{Namespace: "ns1", Kind: naming.KindSvc, Name: "parent"}
	s.state.GlobalExpect = instance.MonitorGlobalExpectPurged
	s.state.Children = map[string]status.T{child.String() + "@" + s.localhost: status.Down}
	instance.StatusData.Set(child, s.localhost, &instance.Status{Avail: status.Down, Provisioned: provisioned.True})
	t.Cleanup(func() { instance.StatusData.Unset(child, s.localhost) })
	s.ask(t, uuid.New())
	s.orchestrate()
	assert.Equal(t, shuttingQueued, s.queued)
}

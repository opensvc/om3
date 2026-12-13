package imon

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/provisioned"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/status"
)

// newWaitVolumesTestManager returns a follower waiting for the leader node2
// of a provision, which provisioned: the local instance has a volume
// resource of the vol testvol/vol/data, not provisioned here.
func newWaitVolumesTestManager(t *testing.T) (*Manager, naming.Path) {
	t.Helper()
	m := newProvisionedTestManager(instance.MonitorStateWaitLeader)
	vol := naming.Path{Namespace: "testvol", Kind: naming.KindVol, Name: "data"}
	m.leaderWaited = leaderWaited{node: "node2", orchestrationID: m.state.OrchestrationID}
	m.instStatus[m.localhost] = instance.Status{
		Avail:       status.Down,
		Provisioned: provisioned.False,
		Resources: instance.ResourceStatuses{
			"volume#1": resource.Status{Type: "volume", Info: map[string]any{"path": vol.String()}},
		},
	}
	m.instMonitor["node2"] = instance.Monitor{
		State:           instance.MonitorStateIdle,
		OrchestrationID: m.state.OrchestrationID,
		IsLeader:        true,
	}
	m.instStatus["node2"] = instance.Status{Avail: status.Up, Provisioned: provisioned.True}
	require.True(t, m.hasLeaderProvisioned())
	t.Cleanup(func() {
		instance.ConfigData.Unset(vol, m.localhost)
		instance.ConfigData.Unset(vol, "node2")
	})
	return m, vol
}

// The leader makes the vol of a volume resource in its provision, and its
// daemon publishes the configuration of the vol after the provision is done.
// A follower provisioned as soon as the leader was, before the
// configuration reached its node: "volume testvol/vol/data has no
// configuration on node", provision failed (QA RHEL 10, test 622.03). It
// waits for the configuration now, the vol unknown to it, then known on the
// leader for this node too, and provisions once the configuration arrived.
func TestAFollowerWaitsForTheVolumeTheLeaderMade(t *testing.T) {
	m, vol := newWaitVolumesTestManager(t)
	queued := queuedActions(t)

	m.provisionedFromWaitLeader()
	require.Empty(t, *queued, "no configuration of the vol known anywhere yet")
	require.Equal(t, instance.MonitorStateWaitLeader, m.state.State)

	instance.ConfigData.Set(vol, "node2", &instance.Config{Scope: []string{"node2", m.localhost}})
	m.provisionedFromWaitLeader()
	require.Empty(t, *queued, "the configuration of the leader names this node, not fetched yet")

	instance.ConfigData.Set(vol, m.localhost, &instance.Config{Scope: []string{"node2", m.localhost}})
	m.provisionedFromWaitLeader()
	require.Equal(t, []instance.MonitorState{instance.MonitorStateProvisionProgress}, *queued)
	require.True(t, m.waitVolumes.since.IsZero(), "the wait is over")
}

// A vol made before this node was added to the object names other nodes
// only: the follower does not wait for it, and the volume resource says to
// add the node to the vol.
func TestAFollowerDoesNotWaitForAVolumeMadeForOtherNodes(t *testing.T) {
	m, vol := newWaitVolumesTestManager(t)
	queued := queuedActions(t)
	instance.ConfigData.Set(vol, "node2", &instance.Config{Scope: []string{"node2"}})

	m.provisionedFromWaitLeader()
	require.Equal(t, []instance.MonitorState{instance.MonitorStateProvisionProgress}, *queued)
}

// The wait lasts waitVolumesTimeout at most: a vol never published, as one
// the leader did not make, does not hold the follower for ever.
func TestAFollowerProvisionsAfterWaitingTheVolumesLongEnough(t *testing.T) {
	m, _ := newWaitVolumesTestManager(t)
	queued := queuedActions(t)

	m.provisionedFromWaitLeader()
	require.Empty(t, *queued)
	m.waitVolumes.since = time.Now().Add(-waitVolumesTimeout - time.Second)
	m.provisionedFromWaitLeader()
	require.Equal(t, []instance.MonitorState{instance.MonitorStateProvisionProgress}, *queued)
}

// A wait left by an orchestration that ended does not count for the next
// one: its start is not the start of the wait of the next.
func TestAWaitForVolumesOfAnotherOrchestrationStartsOver(t *testing.T) {
	m, _ := newWaitVolumesTestManager(t)
	queued := queuedActions(t)
	m.waitVolumes.since = time.Now().Add(-waitVolumesTimeout - time.Second)

	m.provisionedFromWaitLeader()
	require.Empty(t, *queued, "the wait of another orchestration is not this one")
	require.Equal(t, m.state.OrchestrationID, m.waitVolumes.orchestrationID)
}

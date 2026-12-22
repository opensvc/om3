package imon

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/status"
)

// A parent n/a has nothing to start, as one whose only resources are tagged
// noaction: it is as started as it gets, and its children start, as in v2,
// whose STARTED_STATES are n/a and up. The children used to wait for ever for
// a parent never to be up.
func TestAParentNotApplicableDoesNotHoldItsChildren(t *testing.T) {
	cases := map[status.T]bool{
		status.Up:            false,
		status.NotApplicable: false,
		status.Undef:         false,
		status.Down:          true,
		status.Warn:          true,
		status.StandbyUp:     true,
		status.StandbyDown:   true,
	}
	for avail, waits := range cases {
		t.Run(avail.String(), func(t *testing.T) {
			m := newProvisionedTestManager(instance.MonitorStateIdle)
			m.state.Parents = map[string]status.T{"parent@node1": avail}
			require.Equal(t, waits, m.setWaitParents())
			if waits {
				require.Equal(t, instance.MonitorStateWaitParents, m.state.State)
			} else {
				require.Equal(t, instance.MonitorStateIdle, m.state.State)
			}
		})
	}
}

// A child waiting for its parents goes on when the parent turns n/a.
func TestAChildStopsWaitingAParentTurnedNotApplicable(t *testing.T) {
	m := newProvisionedTestManager(instance.MonitorStateWaitParents)
	m.state.Parents = map[string]status.T{"parent@node1": status.NotApplicable}
	require.False(t, m.setWaitParents())
	require.Equal(t, instance.MonitorStateIdle, m.state.State)
}

// The leader of a provision goes on with a parent n/a.
func TestTheLeaderProvisionsWithAParentNotApplicable(t *testing.T) {
	m := newProvisionedTestManager(instance.MonitorStateIdle)
	m.state.IsLeader = true
	m.state.Parents = map[string]status.T{"parent@node1": status.NotApplicable}
	queued := queuedActions(t)

	m.orchestrateProvisioned()
	require.NotEqual(t, instance.MonitorStateWaitParents, m.state.State)
	require.Equal(t, []instance.MonitorState{instance.MonitorStatePreflightProgress}, *queued)
}

// The node whose parent is n/a leads the provision of a failover child, as
// the one whose parent is up does.
func TestAProvisionIsLedFromTheNodeWhoseParentsAreNotApplicable(t *testing.T) {
	m := newParentsTestManager(instance.MonitorStateIdle, status.Down, status.NotApplicable)
	require.Equal(t, "node2", m.provisioningLeader())
	require.False(t, m.areParentsUp("node1"))
	require.True(t, m.areParentsUp("node2"))
}

package imon

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/status"
)

// A drbd demoted to secondary on the instance started is restarted, its start
// promoting it. It is not on an instance not started, where secondary is its
// place, nor while a peer has it primary, as the destination of a live move
// whose source did not stop its volume yet, nor once the other resources are
// stopped, as the ones of a volume stopped with the service using it.
func TestASecondaryDrbdIsRestartedOnTheStartedInstanceOnly(t *testing.T) {
	for name, tc := range map[string]struct {
		started     bool
		app         status.T
		isStandby   bool
		peer        status.T
		wantRestart bool
	}{
		"started":                             {true, status.Up, true, status.Standby, true},
		"started, the app stopped":            {true, status.Down, true, status.Standby, false},
		"started, the app warn":               {true, status.Warn, true, status.Standby, true},
		"started, not a standby resource":     {true, status.Up, false, status.Standby, true},
		"started, primary on the peer":        {true, status.Up, true, status.Up, false},
		"not started":                         {false, status.Up, true, status.Standby, false},
		"not started, primary on the peer":    {false, status.Up, true, status.Up, false},
		"not started, not a standby resource": {false, status.Up, false, status.Down, false},
	} {
		t.Run(name, func(t *testing.T) {
			m := newRestartTestManager(status.Warn, status.Standby)
			m.instStatus[m.localhost] = instance.Status{Resources: instance.ResourceStatuses{
				"disk#1": {Status: status.Standby, IsStandby: tc.isStandby},
				"app#1":  {Status: tc.app},
			}}
			m.instStatus["node2"] = instance.Status{Resources: instance.ResourceStatuses{"disk#1": {Status: tc.peer}}}
			rcfg := &instance.ResourceConfig{IsStandby: tc.isStandby, Restart: 2}
			rmon := &instance.ResourceMonitor{Restart: &instance.ResourceMonitorRestart{Remaining: 2}}
			needRestart, needMonitorAction, err := m.orchestrateResourcePlan("", "disk#1", rcfg, rmon, resource.Status{Status: status.Standby, IsStandby: tc.isStandby}, tc.started)
			require.NoError(t, err)
			assert.Equal(t, tc.wantRestart, needRestart)
			assert.False(t, needMonitorAction)
		})
	}
}

// The promotion of a drbd of a container is planned on what the same container
// of the peers says, not on their resource of the same rid out of it.
func TestAnEncapDrbdIsLookedForInTheContainerOfThePeers(t *testing.T) {
	encap := func(rid string, s status.T) instance.EncapMap {
		return instance.EncapMap{rid: {Status: instance.Status{Resources: instance.ResourceStatuses{"disk#1": {Status: s}}}}}
	}
	for name, tc := range map[string]struct {
		peer        instance.Status
		wantRestart bool
	}{
		"primary in the container":     {instance.Status{Encap: encap("container#1", status.Up)}, false},
		"primary in another container": {instance.Status{Encap: encap("container#2", status.Up)}, true},
		"the rid up out of it": {instance.Status{
			Resources: instance.ResourceStatuses{"disk#1": {Status: status.Up}},
			Encap:     encap("container#1", status.Standby),
		}, true},
	} {
		t.Run(name, func(t *testing.T) {
			m := newRestartTestManager(status.Up, status.Up)
			m.instStatus[m.localhost] = instance.Status{Resources: instance.ResourceStatuses{"container#1": {Status: status.Up}}}
			m.instStatus["node2"] = tc.peer
			rcfg := &instance.ResourceConfig{IsStandby: true, Restart: 2}
			rmon := &instance.ResourceMonitor{Restart: &instance.ResourceMonitorRestart{Remaining: 2}}
			needRestart, _, err := m.orchestrateResourcePlan("container#1", "disk#1", rcfg, rmon, resource.Status{Status: status.Standby, IsStandby: true}, true)
			require.NoError(t, err)
			assert.Equal(t, tc.wantRestart, needRestart)
		})
	}
}

package imon

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/provisioned"
	"github.com/opensvc/om3/v3/core/status"
)

// A volume purged on a node where the service using it is down waits for the
// service instance to be unprovisioned or deleted, as it waits for a service
// up: deleted first, the volume takes away the mount point the unprovision of
// the share of the service reads. A service whose own purge failed releases
// it, and a volume started does not wait for a service down.
func TestAPurgedVolumeWaitsForItsProvisionedChildInstance(t *testing.T) {
	child := naming.Path{Namespace: "ns", Kind: naming.KindSvc, Name: "nfs"}
	relation := child.String() + "@node1"
	defer instance.StatusData.Unset(child, "node1")
	defer instance.MonitorData.Unset(child, "node1")

	newManager := func(globalExpect instance.MonitorGlobalExpect) *Manager {
		m := newTestManager(&pubSpy{})
		m.path = naming.Path{Namespace: "ns", Kind: naming.KindVol, Name: "nfs-data"}
		m.state.GlobalExpect = globalExpect
		m.state.Children = map[string]status.T{relation: status.Down}
		return m
	}
	setChild := func(p provisioned.T, globalExpect instance.MonitorGlobalExpect, state instance.MonitorState) {
		instance.StatusData.Set(child, "node1", &instance.Status{Avail: status.Down, Provisioned: p})
		instance.MonitorData.Set(child, "node1", &instance.Monitor{GlobalExpect: globalExpect, State: state})
	}

	setChild(provisioned.True, instance.MonitorGlobalExpectPurged, instance.MonitorStateUnprovisionProgress)
	assert.True(t, newManager(instance.MonitorGlobalExpectPurged).setWaitChildren(), "purge, child provisioned")
	assert.True(t, newManager(instance.MonitorGlobalExpectUnprovisioned).setWaitChildren(), "unprovision, child provisioned")
	assert.False(t, newManager(instance.MonitorGlobalExpectStarted).setWaitChildren(), "start, child down")

	setChild(provisioned.False, instance.MonitorGlobalExpectPurged, instance.MonitorStateUnprovisionSuccess)
	assert.True(t, newManager(instance.MonitorGlobalExpectPurged).setWaitChildren(), "purge, child unprovisioned, its instance being deleted")
	assert.False(t, newManager(instance.MonitorGlobalExpectUnprovisioned).setWaitChildren(), "unprovision, child unprovisioned")

	setChild(provisioned.True, instance.MonitorGlobalExpectPurged, instance.MonitorStatePurgeFailed)
	assert.False(t, newManager(instance.MonitorGlobalExpectPurged).setWaitChildren(), "child purge failed")

	setChild(provisioned.True, instance.MonitorGlobalExpectNone, instance.MonitorStateStartFailure)
	assert.True(t, newManager(instance.MonitorGlobalExpectPurged).setWaitChildren(), "child not torn down")

	instance.StatusData.Unset(child, "node1")
	instance.MonitorData.Unset(child, "node1")
	assert.False(t, newManager(instance.MonitorGlobalExpectPurged).setWaitChildren(), "child deleted")
}

// A volume whose service dropped its volume resource from its configuration,
// rather than unprovisioning it, keeps the service in its children: its stop
// and its purge do not wait for the service, whose configuration uses it no
// more, on the node of the relation, or on every node for a relation to the
// whole service. A service whose configuration is unknown, or still uses the
// volume, is waited for, and the children of another kind of object are kept.
func TestAVolumeWaitsNotForAChildUsingItNoMore(t *testing.T) {
	vol := naming.Path{Namespace: "system", Kind: naming.KindVol, Name: "dns4"}
	child := naming.Path{Namespace: "system", Kind: naming.KindSvc, Name: "dns4"}
	defer instance.ConfigData.Unset(child, "node1")
	defer instance.ConfigData.Unset(child, "node2")

	newManager := func(p naming.Path, relation string, globalExpect instance.MonitorGlobalExpect) *Manager {
		m := newTestManager(&pubSpy{})
		m.path = p
		m.state.GlobalExpect = globalExpect
		m.state.Children = map[string]status.T{relation: status.Up}
		return m
	}
	setConfig := func(node string, uses ...string) {
		instance.ConfigData.Set(child, node, &instance.Config{ActorConfig: &instance.ActorConfig{Uses: uses}})
	}
	onNode1 := child.String() + "@node1"

	assert.True(t, newManager(vol, onNode1, instance.MonitorGlobalExpectPurged).setWaitChildren(), "configuration unknown")

	setConfig("node1", vol.String())
	assert.True(t, newManager(vol, onNode1, instance.MonitorGlobalExpectPurged).setWaitChildren(), "child using the volume")
	assert.True(t, newManager(vol, onNode1, instance.MonitorGlobalExpectStopped).setWaitChildren(), "stop, child using the volume")

	setConfig("node1", "system/cfg/dns4")
	assert.False(t, newManager(vol, onNode1, instance.MonitorGlobalExpectPurged).setWaitChildren(), "child using the volume no more")
	assert.False(t, newManager(vol, onNode1, instance.MonitorGlobalExpectStopped).setWaitChildren(), "stop, child using the volume no more")

	svc := naming.Path{Namespace: "system", Kind: naming.KindSvc, Name: "parent"}
	assert.True(t, newManager(svc, onNode1, instance.MonitorGlobalExpectStopped).setWaitChildren(), "the children of a svc are kept")

	setConfig("node2", vol.String())
	assert.True(t, newManager(vol, child.String(), instance.MonitorGlobalExpectPurged).setWaitChildren(), "whole object, used on a node")
	setConfig("node2")
	assert.False(t, newManager(vol, child.String(), instance.MonitorGlobalExpectPurged).setWaitChildren(), "whole object, used on no node")

	// A node of the scope of the child whose configuration is unknown, as
	// a node not heard from, may still use the volume.
	scoped := func(node string) {
		instance.ConfigData.Set(child, node, &instance.Config{Scope: []string{"node1", "node2", "node3"}, ActorConfig: &instance.ActorConfig{}})
	}
	scoped("node1")
	scoped("node2")
	assert.True(t, newManager(vol, child.String(), instance.MonitorGlobalExpectPurged).setWaitChildren(), "whole object, a node of its scope unknown")
	defer instance.ConfigData.Unset(child, "node3")
	scoped("node3")
	assert.False(t, newManager(vol, child.String(), instance.MonitorGlobalExpectPurged).setWaitChildren(), "whole object, every node of its scope using it no more")
}

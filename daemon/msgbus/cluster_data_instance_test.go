package msgbus

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/clusterdump"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/util/pubsub"
)

// clusterDataWithInstance is the cluster data of node n1 holding the
// instance of p with a config, a monitor and a status, and another one of
// other.
func clusterDataWithInstance(p, other naming.Path) *ClusterData {
	return NewClusterData(&clusterdump.Data{Cluster: clusterdump.Cluster{Node: map[string]node.Node{
		"n1": {Instance: map[string]instance.Instance{
			p.String():     {Config: &instance.Config{}, Monitor: &instance.Monitor{}, Status: &instance.Status{}},
			other.String(): {Config: &instance.Config{}, Monitor: &instance.Monitor{}, Status: &instance.Status{}},
		}},
	}}})
}

// TestInstanceOfADeletedObjectLeavesTheClusterData pins that the instance of
// an object deleted, its config, monitor and status deleted one by one in
// any order, leaves the cluster data with the last of them, rather than stay
// with every part null until the daemon restarts. An instance keeping a
// part stays, and the other instances are left as they were.
func TestInstanceOfADeletedObjectLeavesTheClusterData(t *testing.T) {
	p := naming.Path{Namespace: "test", Kind: naming.KindCfg, Name: "deleted"}
	other := naming.Path{Namespace: "test", Kind: naming.KindSvc, Name: "kept"}
	config := &InstanceConfigDeleted{Node: "n1", Path: p}
	monitor := &InstanceMonitorDeleted{Node: "n1", Path: p}
	status := &InstanceStatusDeleted{Node: "n1", Path: p}
	for name, order := range map[string][]pubsub.Messager{
		"config, monitor, status": {config, monitor, status},
		"status, config, monitor": {status, config, monitor},
		"monitor, status, config": {monitor, status, config},
	} {
		t.Run(name, func(t *testing.T) {
			data := clusterDataWithInstance(p, other)
			for i, m := range order {
				data.ApplyMessage(m)
				inst, ok := data.Cluster.Node["n1"].Instance[p.String()]
				if i < len(order)-1 {
					require.True(t, ok, "the instance left with a part still held, after %d deletions", i+1)
					assert.False(t, inst.IsZero())
				} else {
					assert.False(t, ok, "the instance of the object deleted stays: %+v", inst)
				}
			}
			kept, ok := data.Cluster.Node["n1"].Instance[other.String()]
			assert.True(t, ok && kept.Config != nil && kept.Monitor != nil && kept.Status != nil, "the other instance changed")
		})
	}
}

// TestInstanceOfADeletedObjectInTheOrderOfTheDaemon pins the order a node
// deletes the instance of an object in, icfg, istat, then imon publishing
// the status deletion again and the monitor one: the second status
// deletion changes nothing, and the key leaves with the monitor.
func TestInstanceOfADeletedObjectInTheOrderOfTheDaemon(t *testing.T) {
	p := naming.Path{Namespace: "test", Kind: naming.KindSvc, Name: "deleted"}
	other := naming.Path{Namespace: "test", Kind: naming.KindSvc, Name: "kept"}
	data := clusterDataWithInstance(p, other)
	steps := []struct {
		message pubsub.Messager
		left    bool
	}{
		{&InstanceConfigDeleted{Node: "n1", Path: p}, true},
		{&InstanceStatusDeleted{Node: "n1", Path: p}, true},
		{&InstanceStatusDeleted{Node: "n1", Path: p}, true},
		{&InstanceMonitorDeleted{Node: "n1", Path: p}, false},
	}
	for i, step := range steps {
		data.ApplyMessage(step.message)
		inst, ok := data.Cluster.Node["n1"].Instance[p.String()]
		require.Equal(t, step.left, ok, "step %d", i)
		if ok {
			assert.NotNil(t, inst.Monitor, "step %d: the monitor is the part left", i)
		}
	}
}

// TestInstanceOfAnObjectCreatedAgain pins that an object created again under
// the path of one deleted has its instance back, and that a deletion of the
// former one arriving late takes from it the part it names only.
func TestInstanceOfAnObjectCreatedAgain(t *testing.T) {
	p := naming.Path{Namespace: "test", Kind: naming.KindSvc, Name: "again"}
	data := clusterDataWithInstance(p, naming.Path{Namespace: "test", Kind: naming.KindSvc, Name: "kept"})
	for _, m := range []pubsub.Messager{&InstanceConfigDeleted{Node: "n1", Path: p}, &InstanceStatusDeleted{Node: "n1", Path: p}, &InstanceMonitorDeleted{Node: "n1", Path: p}} {
		data.ApplyMessage(m)
	}
	_, ok := data.Cluster.Node["n1"].Instance[p.String()]
	require.False(t, ok)

	data.ApplyMessage(&InstanceConfigUpdated{Node: "n1", Path: p, Value: instance.Config{}})
	data.ApplyMessage(&InstanceStatusUpdated{Node: "n1", Path: p, Value: instance.Status{}})
	inst, ok := data.Cluster.Node["n1"].Instance[p.String()]
	require.True(t, ok, "the instance of the object created again")
	require.True(t, inst.Config != nil && inst.Status != nil)

	data.ApplyMessage(&InstanceStatusDeleted{Node: "n1", Path: p})
	inst, ok = data.Cluster.Node["n1"].Instance[p.String()]
	assert.True(t, ok && inst.Config != nil && inst.Status == nil, "a late status deletion takes the status only: %+v", inst)
}

// TestInstanceDeletionOfAnUnknownNodeOrInstance pins that a deletion naming
// a node or an instance the cluster data does not hold changes nothing.
func TestInstanceDeletionOfAnUnknownNodeOrInstance(t *testing.T) {
	p := naming.Path{Namespace: "test", Kind: naming.KindSvc, Name: "kept"}
	absent := naming.Path{Namespace: "test", Kind: naming.KindSvc, Name: "absent"}
	data := clusterDataWithInstance(p, naming.Path{Namespace: "test", Kind: naming.KindSvc, Name: "other"})
	for _, m := range []pubsub.Messager{
		&InstanceConfigDeleted{Node: "n2", Path: p}, &InstanceMonitorDeleted{Node: "n2", Path: p}, &InstanceStatusDeleted{Node: "n2", Path: p},
		&InstanceConfigDeleted{Node: "n1", Path: absent}, &InstanceMonitorDeleted{Node: "n1", Path: absent}, &InstanceStatusDeleted{Node: "n1", Path: absent},
	} {
		require.NotPanics(t, func() { data.ApplyMessage(m) })
	}
	_, ok := data.Cluster.Node["n2"]
	assert.False(t, ok, "a node was made up")
	assert.Len(t, data.Cluster.Node["n1"].Instance, 2)
}

package imon

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/core/topology"
)

// newFlexWithoutFlexDataTestManager returns the manager of a flex object up
// on its two nodes, whose status holds no flex data: a peer of another
// version may publish its instance config without them.
func newFlexWithoutFlexDataTestManager() *Manager {
	m := newTestManager(&pubSpy{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m.ctx = ctx
	m.instConfig.Scope = []string{"node1", "node2"}
	m.scopeNodes = []string{"node1", "node2"}
	m.nodeStatus = map[string]node.Status{"node1": {}, "node2": {}}
	m.instStatus["node1"] = instance.Status{Avail: status.Up}
	m.instStatus["node2"] = instance.Status{Avail: status.Up}
	m.objStatus = object.Status{
		ActorStatus: &object.ActorStatus{
			Avail:            status.Up,
			Topology:         topology.Flex,
			UpInstancesCount: 2,
		},
	}
	return m
}

// A flex object whose status holds no flex data has no target: the leader
// is computed as for a failover object, no instance is stopped for a target
// it does not know, and a failed start is cleared as the object is up,
// where reading the missing target crashed the daemon.
func TestFlexWithoutFlexData(t *testing.T) {
	m := newFlexWithoutFlexDataTestManager()
	assert.NotPanics(t, func() { m.newIsLeader() })

	assert.NotPanics(t, m.orchestrateHAStop)
	assert.Equal(t, instance.MonitorStateIdle, m.state.State, "nothing stopped")

	m.state.State = instance.MonitorStateStartFailure
	assert.NotPanics(t, m.clearStartFailed)
	assert.Equal(t, instance.MonitorStateIdle, m.state.State, "the failed start is cleared, the object being up")
}

// The target of a flex object with its flex data is read, and an object of
// another topology, or a flex one without its flex data, has none.
func TestFlexTarget(t *testing.T) {
	m := newFlexWithoutFlexDataTestManager()
	_, ok := m.flexTarget()
	assert.False(t, ok)

	m.objStatus.Flex = &object.FlexStatus{Target: 2}
	target, ok := m.flexTarget()
	assert.True(t, ok)
	assert.Equal(t, 2, target)

	m.objStatus.Topology = topology.Failover
	_, ok = m.flexTarget()
	assert.False(t, ok)
}

// A flex object whose status holds no flex data is started with one instance
// up, as a failover object: with no instance up, it is not, and is started.
func TestFlexWithoutFlexDataIsStartedWithOneInstanceUp(t *testing.T) {
	m := newFlexWithoutFlexDataTestManager()
	m.objStatus.Avail = status.Down
	m.objStatus.UpInstancesCount = 0
	assert.False(t, m.isStarted(), "no instance up")

	m.objStatus.Avail = status.Warn
	m.objStatus.UpInstancesCount = 1
	assert.True(t, m.isStarted(), "one instance up")

	m.objStatus.Flex = &object.FlexStatus{Target: 2}
	assert.False(t, m.isStarted(), "the target read when there is one")
}

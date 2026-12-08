package cstat

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/agentinfo"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/pubsub"
)

type pubSpy struct {
	msgs []pubsub.Messager
}

func (p *pubSpy) Pub(m pubsub.Messager, _ ...pubsub.Label) {
	p.msgs = append(p.msgs, m)
}

func (p *pubSpy) last(t *testing.T) msgbus.ClusterStatusUpdated {
	t.Helper()
	require.NotEmpty(t, p.msgs)
	c, ok := p.msgs[len(p.msgs)-1].(*msgbus.ClusterStatusUpdated)
	require.True(t, ok)
	return *c
}

func newTestT(spy *pubSpy) *T {
	o := New(nil)
	o.publisher = spy
	o.log = plog.NewDefaultLogger()
	return o
}

// The cluster is compatible while every peer says the data format level of
// this node, whatever the compat of their agent, and is not once one says
// another. A peer not heard yet, or forgotten, does not count.
func TestIsCompatIsTheDataLevelOfThePeers(t *testing.T) {
	spy := &pubSpy{}
	o := newTestT(spy)
	o.onNodeStatusUpdated(&msgbus.NodeStatusUpdated{Node: "n1", Value: node.Status{Compat: 2}})
	o.onNodeStatusUpdated(&msgbus.NodeStatusUpdated{Node: "n2", Value: node.Status{Compat: 1}})
	assert.True(t, spy.last(t).Value.IsCompat, "the compat of the agents differ")

	o.onHeartbeatPeerCompatUpdated(&msgbus.HeartbeatPeerCompatUpdated{Node: "n2", Value: node.PeerCompat{DataCompat: agentinfo.DataCompat}})
	o.onHeartbeatPeerCompatUpdated(&msgbus.HeartbeatPeerCompatUpdated{Node: "n3"})
	assert.True(t, o.state.IsCompat, "n3 not heard yet")

	n := len(spy.msgs)
	o.onHeartbeatPeerCompatUpdated(&msgbus.HeartbeatPeerCompatUpdated{Node: "n3", Value: node.PeerCompat{DataCompat: agentinfo.DataCompat + 1, IsIgnored: true}})
	require.Len(t, spy.msgs, n+1, "published on change")
	assert.False(t, spy.last(t).Value.IsCompat)

	o.onForgetPeer(&msgbus.ForgetPeer{Node: "n3"})
	assert.True(t, spy.last(t).Value.IsCompat, "n3 forgotten")
}

// A frozen peer forgotten no longer makes the cluster frozen.
func TestAForgottenFrozenPeerIsForgotten(t *testing.T) {
	spy := &pubSpy{}
	o := newTestT(spy)
	o.onNodeStatusUpdated(&msgbus.NodeStatusUpdated{Node: "n1"})
	o.onNodeStatusUpdated(&msgbus.NodeStatusUpdated{Node: "n2", Value: node.Status{FrozenAt: time.Now()}})
	assert.True(t, spy.last(t).Value.IsFrozen)

	o.onForgetPeer(&msgbus.ForgetPeer{Node: "n2"})
	assert.False(t, spy.last(t).Value.IsFrozen)
}

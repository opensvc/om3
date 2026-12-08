package cstat

import (
	"github.com/opensvc/om3/v3/core/agentinfo"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/hostname"
	"github.com/opensvc/om3/v3/util/pubsub"
)

func (o *T) onNodeStatusUpdated(c *msgbus.NodeStatusUpdated) {
	o.nodeStatus[c.Node] = c.Value
	o.update()
}

func (o *T) onHeartbeatPeerCompatUpdated(c *msgbus.HeartbeatPeerCompatUpdated) {
	o.peerDataCompat[c.Node] = c.Value.DataCompat
	o.update()
}

// onForgetPeer forgets a peer dropped: a node removed from the cluster, or
// down, no longer makes the cluster frozen or incompatible.
func (o *T) onForgetPeer(c *msgbus.ForgetPeer) {
	delete(o.nodeStatus, c.Node)
	delete(o.peerDataCompat, c.Node)
	o.update()
}

func (o *T) update() {
	o.updateCompat()
	o.updateFrozen()
	if o.change {
		o.change = false
		localhost := hostname.Hostname()
		labelLocalhost := pubsub.Label{"node", localhost}
		o.publisher.Pub(&msgbus.ClusterStatusUpdated{Node: localhost, Value: o.state}, labelLocalhost)
	}
}

// updateCompat says the nodes exchange their data: every peer says, in its
// hb messages, the data format level of this node. A peer not heard yet
// says none. The compat of the nodes, the configurations their agent reads,
// is not considered: it differs during an upgrade adding an object kind,
// the nodes still exchanging their data, and the commands depending on it
// check it themselves.
func (o *T) updateCompat() {
	getCompat := func() bool {
		for _, level := range o.peerDataCompat {
			if level != 0 && level != agentinfo.DataCompat {
				return false
			}
		}
		return true
	}
	if compat := getCompat(); o.state.IsCompat != compat {
		o.state.IsCompat = compat
		o.change = true
	}
}

func (o *T) updateFrozen() {
	getFrozen := func() bool {
		for _, nodeStatus := range o.nodeStatus {
			if nodeStatus.IsFrozen() {
				return true
			}
		}
		return false
	}
	if frozen := getFrozen(); o.state.IsFrozen != frozen {
		o.state.IsFrozen = frozen
		o.change = true
	}
}

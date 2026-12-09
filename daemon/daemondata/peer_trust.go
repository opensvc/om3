package daemondata

import (
	"github.com/opensvc/om3/v3/core/cluster"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/pubsub"
)

// hbTrust returns the trust this node says in its hb messages: the one its
// listener published, pending until it installed the ca.
func (d *data) hbTrust() *node.Trust {
	if d.localTrust == nil {
		v := node.Trust{State: node.TrustPending}.Signed(d.localNode, clusterSecret())
		return &v
	}
	return d.localTrust.DeepCopy()
}

// clusterSecret returns the cluster secret the trusts are signed with, ""
// before the cluster config is read.
func clusterSecret() string {
	if !cluster.ConfigData.IsSet() {
		return ""
	}
	return cluster.ConfigData.Get().Secret()
}

// onLocalTrustUpdated records the trust the listener published for this
// node, which the next hb messages say.
func (d *data) onLocalTrustUpdated(m *msgbus.NodeTrustUpdated) {
	if m.Node != d.localNode {
		return
	}
	v := m.Value
	if d.localTrust != nil && *d.localTrust == v {
		return
	}
	d.localTrust = &v
	// the peers learn it from the next message, whatever its kind
	d.needMsg = true
}

// setPeerTrust records what peer says of its cluster ca, as the header of
// its messages says it, and publishes it when it changed. It is read before
// the body of the message is accepted, as the agent: the nodes agree on a ca
// whatever their data levels. A message saying nothing, from an agent before
// it, tells nothing.
//
// A trust whose mac is not the one the cluster secret of this node makes is
// ignored: it is not said by a node of the cluster, or the cluster secrets
// differ, as during their change.
func (d *data) setPeerTrust(peer string, v *node.Trust) {
	if v == nil {
		return
	}
	if !v.Verify(peer, clusterSecret()) {
		d.log.Debugf("ignore the trust of peer %s: its mac is not the one of the cluster secret", peer)
		return
	}
	if prev := node.TrustData.GetByNode(peer); prev != nil && *prev == *v {
		return
	}
	node.TrustData.Set(peer, v.DeepCopy())
	d.publisher.Pub(&msgbus.NodeTrustUpdated{Node: peer, Value: *v}, pubsub.Label{"node", peer}, labelFromPeer)
}

// forgetPeerTrust forgets the trust of a peer dropped, whether its data was
// applied or not: the trust is read from the header of its messages, before
// its data, and a peer whose data was never applied has no node monitor for
// node.DropNode to drop it with. A trust kept would count the node agreeing
// on its former ca once added back, before it says anything.
func (d *data) forgetPeerTrust(peer string) {
	node.TrustData.Unset(peer)
}

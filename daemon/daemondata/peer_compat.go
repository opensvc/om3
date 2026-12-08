package daemondata

import (
	"github.com/opensvc/om3/v3/core/agentinfo"
	"github.com/opensvc/om3/v3/core/hbtype"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/pubsub"
)

// acceptPeerCompat tracks the data format level of the peer msg is from, and
// returns false when the body of msg must not be applied.
//
// The body of a message of another level than this node's is not decoded,
// as msg.BodyIgnored tells: the peer is ignored. This node keeps the last
// data it applied of it, frozen, and forgets the gens exchanged with it, so
// that neither node asks the other a full message it would not read, and
// the events of this node are not kept for a peer that will never apply
// them. The liveness of the peer is told by the hb drivers, from the
// messages they receive, whatever they hold.
//
// A peer ignored back at the level of this node is asked its full data:
// its patches apply to data this node does not have. It is ignored until
// that full data is applied.
func (d *data) acceptPeerCompat(msg *hbtype.Msg) bool {
	peer := msg.Nodename
	known := d.peerCompat[peer]
	if msg.BodyIgnored {
		if !known.IsIgnored {
			d.log.Warnf("peer %s says data format level %d, this node %d: ignore its data, keep the last applied", peer, msg.DataCompat, agentinfo.DataCompat)
			delete(d.hbGens, peer)
			delete(d.hbGens[d.localNode], peer)
			delete(d.hbPatchMsgUpdated, peer)
			delete(d.previousRemoteInfo, peer)
			delete(d.awaitFull, peer)
			if gens := d.clusterData.Cluster.Node[d.localNode].Status.Gen; gens != nil {
				delete(gens, peer)
			}
		}
		// Ignored first: the joined nodes published with its message
		// type would list it otherwise.
		d.setPeerCompat(peer, node.PeerCompat{DataCompat: msg.DataCompat, IsIgnored: true})
		d.setHbMsgType(peer, msg.Kind)
		d.setHbMsgPatchLength(peer, 0)
		return false
	}
	if _, ok := d.awaitFull[peer]; ok {
		return true
	}
	if known.IsIgnored {
		d.log.Infof("peer %s back at the data format level %d of this node: ask its full data", peer, msg.DataCompat)
		if d.awaitFull == nil {
			d.awaitFull = make(map[string]struct{})
		}
		d.awaitFull[peer] = struct{}{}
		d.hbGens[d.localNode][peer] = 0
		delete(d.hbPatchMsgUpdated, peer)
		delete(d.previousRemoteInfo, peer)
		return true
	}
	d.setPeerCompat(peer, node.PeerCompat{DataCompat: msg.DataCompat})
	return true
}

// setPeerAgent records what the agent of peer is, as the header of its
// messages says it, and publishes it when it changed. It is read before the
// body of the message is accepted: the agent of a peer whose data this node
// ignores is known too. A full data applied after says the same. A message
// decoded says the data level of its sender at least: one saying nothing
// tells nothing.
func (d *data) setPeerAgent(peer string, v agentinfo.T) {
	if v == (agentinfo.T{}) {
		return
	}
	nodeData := d.clusterData.Cluster.Node[peer]
	if nodeData.Agent == v {
		return
	}
	nodeData.Agent = v
	d.clusterData.Cluster.Node[peer] = nodeData
	node.AgentData.Set(peer, v.DeepCopy())
	d.publisher.Pub(&msgbus.NodeAgentUpdated{Node: peer, Value: v}, pubsub.Label{"node", peer}, labelFromPeer)
}

// onPeerFullApplied ends the wait of the full data of a peer ignored back at
// the level of this node: its data is applied again. It is told after the
// events of the full data are published, so a reader of both learns the
// peer is no longer ignored once its data is current.
func (d *data) onPeerFullApplied(msg *hbtype.Msg) {
	peer := msg.Nodename
	if _, ok := d.awaitFull[peer]; !ok {
		return
	}
	delete(d.awaitFull, peer)
	d.log.Infof("peer %s full data applied: its data is applied again", peer)
	d.setPeerCompat(peer, node.PeerCompat{DataCompat: msg.DataCompat})
}

// forgetPeerCompat forgets the data format level of a peer dropped, and
// whether it was ignored.
func (d *data) forgetPeerCompat(peer string) {
	delete(d.peerCompat, peer)
	delete(d.awaitFull, peer)
	node.CompatData.Unset(peer)
}

// isPeerDataApplied says whether this node applies the data of peer: a
// peer ignored, or awaited its full data, is not joined.
func (d *data) isPeerDataApplied(peer string) bool {
	if d.peerCompat[peer].IsIgnored {
		return false
	}
	_, awaited := d.awaitFull[peer]
	return !awaited
}

// setPeerCompat records the data format level of peer and whether it is
// ignored, and publishes it when it changed.
func (d *data) setPeerCompat(peer string, v node.PeerCompat) {
	if known, ok := d.peerCompat[peer]; ok && known == v {
		return
	}
	if d.peerCompat == nil {
		d.peerCompat = make(map[string]node.PeerCompat)
	}
	d.peerCompat[peer] = v
	node.CompatData.Set(peer, &v)
	d.hbStatusChanged = true
	d.publisher.Pub(&msgbus.HeartbeatPeerCompatUpdated{Node: peer, Value: v}, pubsub.Label{"node", peer})
}

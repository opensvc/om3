package daemondata

import (
	"slices"
	"sort"
	"time"

	"github.com/opensvc/om3/v3/core/agentinfo"
	"github.com/opensvc/om3/v3/core/clusternode"
	nodepkg "github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/daemon/daemonsubsystem"
	"github.com/opensvc/om3/v3/daemon/hbcache"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/pubsub"
)

func (d *data) setDaemonHeartbeat() {
	lastMessages := make([]daemonsubsystem.HeartbeatLastMessage, 0)
	nodes := make([]string, 0)
	for node := range d.hbMsgPatchLength {
		if !slices.Contains(d.clusterData.Cluster.Config.Nodes, node) {
			// Drop not anymore in cluster config nodes
			hbcache.DropPeer(node)
			continue
		}
		nodes = append(nodes, node)
	}
	sort.Strings(nodes)
	for _, node := range nodes {
		lastMessages = append(lastMessages, d.hbLastMessageOf(node))
	}

	streams, changed := hbcache.Heartbeats()
	subHb := daemonsubsystem.Heartbeat{
		Streams:      streams,
		LastMessages: lastMessages,
		LastMessage:  d.hbLastMessageOf(d.localNode),
	}
	subHb.UpdatedAt = time.Now()
	// The heartbeat status is new, its streams a copy of the cache, and only
	// read from now on: the cache and the message share it, as their readers
	// change neither.
	daemonsubsystem.DataHeartbeat.Set(d.localNode, &subHb)
	labels := []pubsub.Label{d.labelLocalhost}
	if changed {
		labels = append(labels, pubsub.Label{"changed", "true"})
	}
	d.publisher.Pub(&msgbus.DaemonHeartbeatUpdated{Node: d.localNode, Value: subHb}, labels...)
}

// hbLastMessageOf returns what the last message of node says: its type, its
// patch length, its data format level, this node's for the local node, and
// whether its body is ignored.
func (d *data) hbLastMessageOf(node string) daemonsubsystem.HeartbeatLastMessage {
	compat := d.peerCompat[node]
	if node == d.localNode {
		compat = nodepkg.PeerCompat{DataCompat: agentinfo.DataCompat}
	}
	return daemonsubsystem.HeartbeatLastMessage{
		From:        node,
		PatchLength: d.hbMsgPatchLength[node],
		Type:        d.hbMsgType[node],
		DataCompat:  compat.DataCompat,
		IsIgnored:   compat.IsIgnored,
	}
}

func (d *data) setHbMsgPatchLength(node string, length int) {
	d.hbMsgPatchLength[node] = length
}

// setHbMsgType update the sub.hb.mode.x.Type for node,
// if value is changed publish msgbus.HeartbeatMessageTypeUpdated
func (d *data) setHbMsgType(node string, msgType string) {
	previous := d.hbMsgType[node]
	if msgType != previous {
		d.hbMsgType[node] = msgType
		joinedNodes := make([]string, 0)
		for n, v := range d.hbMsgType {
			if v == "patch" && d.isPeerDataApplied(n) {
				joinedNodes = append(joinedNodes, n)
			}
		}
		d.publisher.Pub(&msgbus.HeartbeatMessageTypeUpdated{
			Node:          node,
			From:          previous,
			To:            msgType,
			Nodes:         clusternode.Get(),
			JoinedNodes:   joinedNodes,
			InstalledGens: d.deepCopyLocalGens(),
		}, pubsub.Label{"node", node})
	}
}

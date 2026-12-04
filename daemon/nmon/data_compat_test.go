package nmon

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/opensvc/om3/v3/core/cluster"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/plog"
)

// A peer heard is a live peer, its data applied or not: the one ignored, for
// being of another data format level, is in the votes and in the speaker
// election, so that a cluster upgraded node by node neither splits nor has
// two speakers.
func TestAPeerHeardInAHbHeaderIsLive(t *testing.T) {
	const nodename = "node2"
	m := &Manager{
		localhost:     nodename,
		log:           plog.NewDefaultLogger(),
		publisher:     &recordingPublisher{},
		livePeers:     map[string]bool{nodename: true},
		clusterConfig: cluster.Config{Nodes: []string{"node1", nodename}},
	}
	t.Cleanup(func() { node.StatusData.Unset(nodename) })
	m.updateSpeakerAndPublish()
	assert.True(t, m.nodeStatus.IsLeader, "alone, node2 speaks")

	m.onHeartbeatPeerCompatUpdated(&msgbus.HeartbeatPeerCompatUpdated{
		Node:  "node1",
		Value: node.PeerCompat{DataCompat: node.DataCompat + 1, IsIgnored: true},
	})
	assert.True(t, m.livePeers["node1"], "node1 ignored is live")
	assert.False(t, m.nodeStatus.IsLeader, "node1 speaks")

	m.onHeartbeatPeerCompatUpdated(&msgbus.HeartbeatPeerCompatUpdated{Node: nodename})
	assert.Len(t, m.livePeers, 2)
}

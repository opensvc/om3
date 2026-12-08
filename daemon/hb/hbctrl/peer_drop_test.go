package hbctrl

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/opensvc/om3/v3/core/agentinfo"
	"github.com/opensvc/om3/v3/core/node"
)

// The drop of a stale peer is delayed when it is in maintenance, as a daemon
// restarting is, and when it is of another data format level: it says nothing
// of its maintenance in the data this node ignores, its node monitor frozen,
// and restarts for its upgrade, or the one of this node.
func TestTheDropOfAStaleIgnoredPeerIsDelayed(t *testing.T) {
	node.InitData()
	t.Cleanup(node.InitData)
	assert.Empty(t, dropGraceReason("node2"), "a peer not known")

	node.MonitorData.Set("node2", &node.Monitor{State: node.MonitorStateIdle})
	assert.Empty(t, dropGraceReason("node2"))

	node.CompatData.Set("node2", &node.PeerCompat{DataCompat: agentinfo.DataCompat + 1, IsIgnored: true})
	assert.Equal(t, "of another data format level", dropGraceReason("node2"))

	node.CompatData.Set("node2", &node.PeerCompat{DataCompat: agentinfo.DataCompat})
	assert.Empty(t, dropGraceReason("node2"), "back at the level")

	node.MonitorData.Set("node2", &node.Monitor{State: node.MonitorStateMaintenance})
	assert.Equal(t, "in maintenance state", dropGraceReason("node2"))
}

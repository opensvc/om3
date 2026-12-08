package monitor

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/opensvc/om3/v3/core/agentinfo"
	"github.com/opensvc/om3/v3/core/clusterdump"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/daemon/daemonsubsystem"
)

// The data level of a node is the one its agent says, and, from a daemon
// saying no agent, the one of the last hb message the local node got from
// it.
func TestTheNodeDataLevelIsTheAgentOne(t *testing.T) {
	var f Frame
	f.Current = clusterdump.Data{
		Daemon: daemonsubsystem.DaemonLocal{Nodename: "n1"},
		Cluster: clusterdump.Cluster{Node: map[string]node.Node{
			"n1": {
				Agent: agentinfo.T{DataCompat: 2},
				Daemon: daemonsubsystem.Daemon{Heartbeat: daemonsubsystem.Heartbeat{
					LastMessages: []daemonsubsystem.HeartbeatLastMessage{
						{From: "n2", DataCompat: 1},
						{From: "n3", DataCompat: 1},
					},
				}},
			},
			"n2": {Agent: agentinfo.T{DataCompat: 3}},
		}},
	}
	assert.Equal(t, uint64(2), f.nodeDataCompat("n1"))
	assert.Equal(t, uint64(3), f.nodeDataCompat("n2"), "the agent says it")
	assert.Equal(t, uint64(1), f.nodeDataCompat("n3"), "the hb message says it")
	assert.Equal(t, uint64(0), f.nodeDataCompat("n4"), "not known")
}

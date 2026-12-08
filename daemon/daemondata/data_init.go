package daemondata

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/opensvc/om3/v3/core/agentinfo"
	"github.com/opensvc/om3/v3/core/cluster"
	"github.com/opensvc/om3/v3/core/clusterdump"
	"github.com/opensvc/om3/v3/core/freeze"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/core/schedule"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/daemon/daemonsubsystem"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/file"
	"github.com/opensvc/om3/v3/util/hostname"
	"github.com/opensvc/om3/v3/util/label"
	"github.com/opensvc/om3/v3/util/pubsub"
	"github.com/opensvc/om3/v3/util/san"
	"github.com/opensvc/om3/v3/util/version"
)

var startedAt = time.Now()

func newData() *data {
	localNode := hostname.Hostname()

	nodeData := newNodeData(localNode)

	node.MonitorData.Set(localNode, &nodeData.Monitor)
	node.StatusData.Set(localNode, &nodeData.Status)
	node.StatsData.Set(localNode, &nodeData.Stats)
	node.ConfigData.Set(localNode, &nodeData.Config)
	node.GenData.Set(localNode, &nodeData.Status.Gen)

	daemonsubsystem.DataDaemondata.Set(localNode, &nodeData.Daemon.Daemondata)
	daemonsubsystem.DataHeartbeat.Set(localNode, &nodeData.Daemon.Heartbeat)

	status := clusterdump.Data{
		Cluster: clusterdump.Cluster{
			Status: clusterdump.Status{
				IsCompat: false,
				IsFrozen: true,
			},
			Object: map[string]object.Status{},

			Node: map[string]node.Node{
				localNode: nodeData,
			},
		},
		Daemon: daemonsubsystem.DaemonLocal{
			Nodename: localNode,
		},
	}

	clusterNodes := make(map[string]struct{})
	for _, n := range cluster.ConfigData.Get().Nodes {
		clusterNodes[n] = struct{}{}
	}

	initialMsgType := "undef"
	return &data{
		gen:                nodeData.Status.Gen[localNode],
		hbGens:             map[string]node.Gen{localNode: {localNode: 0}},
		hbMessageType:      initialMsgType,
		hbPatchMsgUpdated:  make(map[string]time.Time),
		runID:              fmt.Sprintf("%s", startedAt),
		peerRuns:           make(map[string]peerRun),
		peerRunCandidates:  make(map[string]peerRunCandidate),
		peerCompat:         make(map[string]node.PeerCompat),
		awaitFull:          make(map[string]struct{}),
		localNode:          localNode,
		clusterNodes:       clusterNodes,
		clusterData:        msgbus.NewClusterData(status.DeepCopy()),
		eventQueue:         make(eventQueue),
		previousRemoteInfo: make(map[string]remoteInfo),
		hbMsgPatchLength:   map[string]int{localNode: 0},
		hbMsgType:          map[string]string{localNode: initialMsgType},
		labelLocalhost:     pubsub.Label{"node", hostname.Hostname()},
	}
}

func newNodeData(localNode string) node.Node {
	nodeFrozenFile := filepath.Join(rawconfig.Paths.Var, "node", "frozen")
	frozen := file.ModTime(nodeFrozenFile)
	now := time.Now()
	nodeStatus := node.Node{
		Config: node.Config{
			// use initial default value
			Labels:          label.M{},
			MaxParallel:     object.DefaultNodeMaxParallel,
			MinAvailMemPct:  0,
			MinAvailSwapPct: 0,
			Schedules:       make([]schedule.Config, 0),
		},
		Instance: map[string]instance.Instance{},
		Monitor: node.Monitor{
			LocalExpect:  node.MonitorLocalExpectNone,
			GlobalExpect: node.MonitorGlobalExpectNone,
			State:        node.MonitorStateRejoin, // this prevents imon orchestration
		},
		Stats: node.Stats{},
		Status: node.Status{
			// The node status the api serves from the start, before the
			// node monitor publishes its own.
			Agent:       version.Version(),
			APIVersion:  api.Version(),
			Arbitrators: map[string]node.ArbitratorStatus{},
			Compat:      agentinfo.ConfigCompat,
			FrozenAt:    frozen,
			Gen:         node.Gen{localNode: 1},

			FrozenScope: freeze.ScopeOf(nodeFrozenFile, freeze.ScopeCluster, freeze.ScopeNode),
		},
		Os: node.Os{
			Paths: san.Paths{},
		},
		Daemon: daemonsubsystem.Daemon{
			Nodename: localNode,

			Pid: os.Getpid(),

			StartedAt: startedAt,

			Daemondata: daemonsubsystem.Daemondata{
				Status: daemonsubsystem.Status{
					ID:           "daemondata",
					ConfiguredAt: now,
					CreatedAt:    now,
					UpdatedAt:    now,
					State:        "running",
				},
			},
		},
	}
	return nodeStatus
}

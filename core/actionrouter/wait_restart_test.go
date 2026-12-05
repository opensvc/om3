package actionrouter

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/clusterdump"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/daemon/daemonsubsystem"
)

const leftBehindID = "6f1c1a52-4c33-4b8a-9d3a-6c1d1b0e3a11"

// fakeUpgradedDaemon is the daemon of node1, upgraded to the data format
// level 2, which ignores node2 at the level 1 and hears node3 at its own.
// node2 answers the orchestration as node2Item says, if not nil.
func fakeUpgradedDaemon(t *testing.T, node2Item *api.OrchestrationItem) *client.T {
	t.Helper()
	status := clusterdump.Data{
		Daemon: daemonsubsystem.DaemonLocal{Nodename: "node1"},
		Cluster: clusterdump.Cluster{Node: map[string]node.Node{
			"node1": {Daemon: daemonsubsystem.Daemon{Heartbeat: daemonsubsystem.Heartbeat{
				LastMessage: daemonsubsystem.HeartbeatLastMessage{From: "node1", DataCompat: 2},
				LastMessages: []daemonsubsystem.HeartbeatLastMessage{
					{From: "node1", DataCompat: 2},
					{From: "node2", DataCompat: 1, IsIgnored: true},
					{From: "node3", DataCompat: 2},
				},
			}}},
		}},
	}
	idle := func(n string) api.NodeItem {
		return api.NodeItem{Meta: api.NodeMeta{Node: n}, Data: api.Node{Monitor: &api.NodeMonitor{State: "idle"}}}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/cluster/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(status)
	})
	mux.HandleFunc("/api/node", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(api.NodeList{Kind: "NodeList", Items: api.NodeItems{idle("node1"), idle("node2"), idle("node3")}})
	})
	mux.HandleFunc("/api/node/name/node2/daemon/orchestration/id/"+leftBehindID, func(w http.ResponseWriter, r *http.Request) {
		if node2Item == nil {
			w.WriteHeader(http.StatusGone)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(node2Item)
	})
	srv := httptest.NewTLSServer(mux)
	t.Cleanup(srv.Close)
	c, err := client.New(client.WithURL(srv.URL), client.WithInsecureSkipVerify(true))
	require.NoError(t, err)
	return c
}

// A node left at another data format level, with the orchestration ended
// there, is named: the nodes upgraded would wait for it for good.
func TestANodeLeftAtAnotherLevelIsNamed(t *testing.T) {
	ended := time.Now()
	failure := "upgrade failed on node2"
	c := fakeUpgradedDaemon(t, &api.OrchestrationItem{OrchestrationID: leftBehindID, State: "failed", EndedAt: &ended, Error: &failure})
	err := leftBehind(context.Background(), c, leftBehindID)
	require.Error(t, err)
	assert.Equal(t, "orchestration "+leftBehindID+": node node2 ended it failed and runs the data format level 1, the nodes upgraded 2: run om node update pkg on it (upgrade failed on node2)", err.Error())
}

// A node of another level still running the orchestration, or not answering
// it, is still upgrading.
func TestANodeStillUpgradingIsNotLeftBehind(t *testing.T) {
	c := fakeUpgradedDaemon(t, &api.OrchestrationItem{OrchestrationID: leftBehindID, State: "running"})
	assert.NoError(t, leftBehind(context.Background(), c, leftBehindID))

	c = fakeUpgradedDaemon(t, nil)
	assert.NoError(t, leftBehind(context.Background(), c, leftBehindID))
}

// A node of another level is not idle, whatever its frozen monitor says.
func TestANodeOfAnotherLevelIsNotIdle(t *testing.T) {
	c := fakeUpgradedDaemon(t, nil)
	assert.Equal(t, "node node2 runs the data format level 1", nodesNotIdle(context.Background(), c, []string{"node1", "node2", "node3"}))
	assert.Empty(t, nodesNotIdle(context.Background(), c, []string{"node1", "node3"}))
}

package tui

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/monitor"
	corenode "github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/daemon/daemonsubsystem"
)

// compatRow returns the row of the COMPAT header, -1 when there is none.
func compatRow(a *App) int {
	for row := 0; row < a.objects.GetRowCount(); row++ {
		if strings.TrimSpace(a.objects.GetCell(row, 3).Text) == "COMPAT" {
			return row
		}
	}
	return -1
}

// The nodes running different data format levels say their level in a
// COMPAT row, the other rows saying nothing of the nodes of another level.
func TestTheCompatRowSaysTheDataLevels(t *testing.T) {
	monitor.InitColor()
	a := newTestApp(t)
	a.Current.Daemon.Nodename = "node1"
	a.Current.Cluster.Config.Nodes = []string{"node1", "node2", "node3"}
	n1 := corenode.Node{}
	n1.Daemon.Heartbeat.LastMessages = []daemonsubsystem.HeartbeatLastMessage{
		{From: "node1", Type: "ping", DataCompat: 2},
		{From: "node2", Type: "patch", DataCompat: 1, IsIgnored: true},
	}
	a.Current.Cluster.Node = map[string]corenode.Node{"node1": n1}

	a.Current.Cluster.Status.IsCompat = true
	a.updateObjects()
	assert.Equal(t, -1, compatRow(a), "no COMPAT row when compatible")

	a.Current.Cluster.Status.IsCompat = false
	a.updateObjects()
	row := compatRow(a)
	require.NotEqual(t, -1, row, "a COMPAT row")
	var levels []string
	for i := range a.Current.Cluster.Config.Nodes {
		levels = append(levels, strings.TrimSpace(a.objects.GetCell(row, a.firstInstanceCol+i).Text))
	}
	assert.Equal(t, []string{"2", "1", "?"}, levels)
}

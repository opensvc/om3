package dns

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/core/topology"
	"github.com/opensvc/om3/v3/daemon/msgbus"
)

var (
	webPath = naming.Path{Name: "web", Namespace: "ns1", Kind: naming.KindSvc}
	webName = "web.ns1.svc.cluster1."
)

// setNodeState sets the monitor state of a node, as the cluster data holds
// it, until the end of the test.
func setNodeState(t *testing.T, nodename string, state node.MonitorState) {
	t.Helper()
	node.MonitorData.Set(nodename, &node.Monitor{State: state})
	t.Cleanup(func() { node.MonitorData.Unset(nodename) })
}

// reportUp feeds the status of an instance up holding addr.
func reportUp(m *Manager, p naming.Path, nodename, addr string) {
	update(m, &msgbus.InstanceStatusUpdated{
		Path: p,
		Node: nodename,
		Value: instance.Status{
			Avail: status.Up,
			Resources: instance.ResourceStatuses{
				"ip#1": resource.Status{Status: status.Up, Info: map[string]any{resource.IPAddrInfoKey: addr}},
			},
		},
	})
}

// orphanOnMaintenance makes the instance of the object on node1 an orphan,
// its status deleted while the node is in maintenance.
func orphanOnMaintenance(t *testing.T, m *Manager, p naming.Path) {
	t.Helper()
	setNodeState(t, "node1", node.MonitorStateMaintenance)
	deleteStatus(m, &msgbus.InstanceStatusDeleted{Path: p, Node: "node1"})
	require.Contains(t, m.orphans, m.stateKey(p, "node1"))
}

// deleteStatus deletes the status of an instance, as the cluster data does.
func deleteStatus(m *Manager, c *msgbus.InstanceStatusDeleted) {
	instance.StatusData.Unset(c.Path, c.Node)
	m.onInstanceStatusDeleted(c)
}

// The records of an instance whose node goes away holding it, its daemon
// stopping in maintenance or restarting, stay published until the node
// reports it again. An instance deleted from a node answering its objects
// loses its records.
func TestTheRecordsOfAnInstanceOfANodeGoingAwayStayPublished(t *testing.T) {
	for _, state := range []node.MonitorState{node.MonitorStateMaintenance, node.MonitorStateInit, node.MonitorStateRejoin} {
		m := dnsManager(t)
		setNodeState(t, "node1", state)
		reportUp(m, webPath, "node1", "10.100.0.7")
		deleteStatus(m, &msgbus.InstanceStatusDeleted{Path: webPath, Node: "node1"})
		require.NotEmpty(t, m.nameIndex[webName], state)
		require.Contains(t, m.orphans, m.stateKey(webPath, "node1"), state)

		setNodeState(t, "node1", node.MonitorStateIdle)
		reportUp(m, webPath, "node1", "10.100.0.7")
		require.NotContains(t, m.orphans, m.stateKey(webPath, "node1"), "reported again")
		require.NotEmpty(t, m.nameIndex[webName])
	}

	m := dnsManager(t)
	setNodeState(t, "node1", node.MonitorStateIdle)
	reportUp(m, webPath, "node1", "10.100.0.7")
	deleteStatus(m, &msgbus.InstanceStatusDeleted{Path: webPath, Node: "node1"})
	require.Empty(t, m.nameIndex[webName], "deleted from a node answering its objects")
	require.Empty(t, m.orphans)
}

// The cluster forgetting the node, the heartbeats dropping it, ends its
// orphans: it holds its instances lost.
func TestTheClusterForgettingTheNodeEndsItsOrphans(t *testing.T) {
	m := dnsManager(t)
	reportUp(m, webPath, "node1", "10.100.0.7")
	orphanOnMaintenance(t, m, webPath)
	deleteStatus(m, &msgbus.InstanceStatusDeleted{Path: webPath, Node: "node1", PeerDropAt: time.Now()})
	require.Empty(t, m.orphans)
	require.Empty(t, m.nameIndex[webName])

	m = dnsManager(t)
	reportUp(m, webPath, "node1", "10.100.0.7")
	deleteStatus(m, &msgbus.InstanceStatusDeleted{Path: webPath, Node: "node1", PeerDropAt: time.Now()})
	require.Empty(t, m.nameIndex[webName], "a node crashed, forgotten once all its heartbeats are stale")

	// The statuses of a node stopped in maintenance left the cluster data
	// at its stop: the drop deletes none, its ForgetPeer event ends them.
	m = dnsManager(t)
	reportUp(m, webPath, "node1", "10.100.0.7")
	orphanOnMaintenance(t, m, webPath)
	m.onForgetPeer(&msgbus.ForgetPeer{Node: "node2"})
	require.NotEmpty(t, m.orphans, "another node forgotten")
	m.onForgetPeer(&msgbus.ForgetPeer{Node: "node1"})
	require.Empty(t, m.orphans)
	require.Empty(t, m.nameIndex[webName])
}

// A node back holding the object, which does not report the instance within
// node.rejoin_grace_period, ends its orphan.
func TestANodeBackNotReportingTheInstanceEndsItsOrphan(t *testing.T) {
	m := dnsManager(t)
	reportUp(m, webPath, "node1", "10.100.0.7")
	orphanOnMaintenance(t, m, webPath)
	instance.ConfigData.Set(webPath, "node1", &instance.Config{})
	setNodeState(t, "node1", node.MonitorStateIdle)
	m.onNodeMonitorUpdated(&msgbus.NodeMonitorUpdated{Node: "node1", Value: node.Monitor{State: node.MonitorStateIdle}})
	m.expireOrphans(time.Now().Add(orphanSweepInterval))
	require.NotEmpty(t, m.orphans, "within node.rejoin_grace_period")
	m.expireOrphans(time.Now().Add(defaultRejoinGracePeriod))
	require.Empty(t, m.orphans, "past node.rejoin_grace_period")
	require.Empty(t, m.nameIndex[webName])
}

// Another node taking the instance of a failover object over ends its
// orphan, an instance of a flex object up on another node does not.
func TestATakeoverEndsTheOrphanOfAFailoverObject(t *testing.T) {
	for _, c := range []struct {
		topology topology.T
		ended    bool
	}{{topology.Failover, true}, {topology.Flex, false}} {
		m := dnsManager(t)
		instance.ConfigData.Set(webPath, "node2", &instance.Config{ActorConfig: &instance.ActorConfig{Topology: c.topology}})
		reportUp(m, webPath, "node1", "10.100.0.7")
		orphanOnMaintenance(t, m, webPath)
		reportUp(m, webPath, "node2", "10.100.0.8")
		_, kept := m.orphans[m.stateKey(webPath, "node1")]
		require.Equal(t, !c.ended, kept, c.topology.String())
	}
}

// An instance of another object taking an address of an orphan ends it: the
// address is no longer the orphan's.
func TestAnAddressTakenEndsTheOrphan(t *testing.T) {
	m := dnsManager(t)
	reportUp(m, webPath, "node1", "10.100.0.7")
	orphanOnMaintenance(t, m, webPath)
	other := naming.Path{Name: "db", Namespace: "ns1", Kind: naming.KindSvc}
	reportUp(m, other, "node2", "10.100.0.9")
	require.Contains(t, m.orphans, m.stateKey(webPath, "node1"), "another address")
	reportUp(m, other, "node2", "10.100.0.7")
	require.NotContains(t, m.orphans, m.stateKey(webPath, "node1"), "its address taken")
	require.Empty(t, m.nameIndex[webName])
}

// A node back answering its objects ends the orphans of the objects it no
// longer holds, and the ones of the objects it deletes, and a node leaving
// the cluster ends its orphans.
func TestANodeNoLongerHoldingTheObjectEndsItsOrphan(t *testing.T) {
	m := dnsManager(t)
	setNodeState(t, "node1", node.MonitorStateRejoin)
	reportUp(m, webPath, "node1", "10.100.0.7")
	deleteStatus(m, &msgbus.InstanceStatusDeleted{Path: webPath, Node: "node1"})
	instance.ConfigData.Set(webPath, "node1", &instance.Config{})
	m.onNodeMonitorUpdated(&msgbus.NodeMonitorUpdated{Node: "node1", Value: node.Monitor{State: node.MonitorStateIdle}})
	m.expireOrphans(time.Now().Add(orphanSweepInterval))
	require.Contains(t, m.orphans, m.stateKey(webPath, "node1"), "back, holding the object")

	m.onInstanceConfigDeleted(&msgbus.InstanceConfigDeleted{Path: webPath, Node: "node1"})
	require.Contains(t, m.orphans, m.stateKey(webPath, "node1"), "deleted while away")
	setNodeState(t, "node1", node.MonitorStateIdle)
	m.onInstanceConfigDeleted(&msgbus.InstanceConfigDeleted{Path: webPath, Node: "node1"})
	require.NotContains(t, m.orphans, m.stateKey(webPath, "node1"), "deleted while answering its objects")

	m = dnsManager(t)
	setNodeState(t, "node1", node.MonitorStateRejoin)
	reportUp(m, webPath, "node1", "10.100.0.7")
	deleteStatus(m, &msgbus.InstanceStatusDeleted{Path: webPath, Node: "node1"})
	instance.ConfigData.Unset(webPath, "node1")
	m.onNodeMonitorUpdated(&msgbus.NodeMonitorUpdated{Node: "node1", Value: node.Monitor{State: node.MonitorStateIdle}})
	require.NotEmpty(t, m.orphans, "back, its configurations maybe not applied yet")
	m.expireOrphans(time.Now().Add(orphanSweepInterval))
	require.Empty(t, m.orphans, "back for a sweep, no longer holding the object")

	m = dnsManager(t)
	reportUp(m, webPath, "node1", "10.100.0.7")
	orphanOnMaintenance(t, m, webPath)
	m.clusterConfig.Nodes = []string{"node2"}
	m.endOrphansOfLeftNodes()
	require.Empty(t, m.orphans, "left the cluster")
}

// A node seen back before the configurations of its instances are applied,
// as its first data says its monitor state first, keeps its orphans: the
// sweep looks a sweep interval later.
func TestANodeBackBeforeItsConfigurationsKeepsItsOrphans(t *testing.T) {
	m := dnsManager(t)
	reportUp(m, webPath, "node1", "10.100.0.7")
	orphanOnMaintenance(t, m, webPath)
	instance.ConfigData.Unset(webPath, "node1")
	m.onNodeMonitorUpdated(&msgbus.NodeMonitorUpdated{Node: "node1", Value: node.Monitor{State: node.MonitorStateIdle}})
	instance.ConfigData.Set(webPath, "node1", &instance.Config{})
	m.expireOrphans(time.Now().Add(orphanSweepInterval))
	require.Contains(t, m.orphans, m.stateKey(webPath, "node1"))
}

// An address two objects hold by design, as an address of the node, is no
// address taken over when the other object reports it again.
func TestASharedAddressTakesNoOrphanOver(t *testing.T) {
	m := dnsManager(t)
	other := naming.Path{Name: "proxy", Namespace: "ns2", Kind: naming.KindSvc}
	reportUp(m, webPath, "node1", "10.29.0.21")
	reportUp(m, other, "node2", "10.29.0.21")
	orphanOnMaintenance(t, m, webPath)
	reportUp(m, other, "node2", "10.29.0.21")
	require.Contains(t, m.orphans, m.stateKey(webPath, "node1"))
}

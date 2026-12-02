package dns

import (
	"fmt"
	"slices"
	"time"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/status"
	"github.com/opensvc/om3/v3/core/topology"
	"github.com/opensvc/om3/v3/daemon/msgbus"
)

// The records of an instance whose status leaves the cluster data while its
// node goes away stay published, as orphans: the apps and the containers of
// the instance outlive its daemon, and their names must go on resolving on
// every node while the daemon restarts, upgrades or is down.
//
// The cluster data tells an instance deleted from a node going away: the
// status of an instance is deleted when the daemon of its node stops, the
// node then in maintenance, and when a restarted daemon sends its first data,
// the node then starting or rejoining. An instance deleted from a node
// answering its objects is deleted, and so are the instances of a node the
// cluster forgets, the heartbeats dropping it once they are all stale, and
// past node.maintenance_grace_period more for a node in maintenance: the
// cluster then holds its instances lost, as a failover object starting
// elsewhere, and the nameservers, which can not tell a daemon down from a
// node down, follow it.
// A daemon crashing leaves the statuses of its instances in the cluster data
// until then, and its records with them.
//
// An orphan ends when the node reports the instance again, which replaces its
// records, and its records go:
//   - when the cluster forgets the node;
//   - when another node serves the failover object;
//   - when another instance takes one of their addresses;
//   - when the node, back, no longer holds the object, or deletes it;
//   - when the node, back for node.rejoin_grace_period, has not reported it;
//   - when the node leaves the cluster.

type (
	// orphan is the record of the records of an instance kept published
	// while its node is away.
	orphan struct {
		since  time.Time
		reason string

		// shared are the addresses of the instance other instances
		// published when it became an orphan: an address several
		// objects hold by design, its holder reporting it again takes
		// nothing over.
		shared map[string]struct{}
	}
)

var (
	// orphanSweepInterval is the delay between two looks for the orphans
	// of the nodes back. A variable for the tests.
	orphanSweepInterval = 10 * time.Second

	// defaultRejoinGracePeriod is node.rejoin_grace_period when the
	// configuration of the node is not known yet.
	defaultRejoinGracePeriod = 90 * time.Second

	// defaultMaintenanceGracePeriod is node.maintenance_grace_period when
	// the configuration of the node is not known yet.
	defaultMaintenanceGracePeriod = 60 * time.Second
)

// orphanReason says why the deletion of the status of an instance leaves its
// records published, empty when it deletes them: its node is away, and not
// forgotten by the cluster.
func (t *Manager) orphanReason(c *msgbus.InstanceStatusDeleted) string {
	if !c.PeerDropAt.IsZero() {
		return ""
	}
	mon := node.MonitorData.GetByNode(c.Node)
	if mon == nil {
		return ""
	}
	if mon.State.IsAwayFromObjects() {
		return fmt.Sprintf("its node is %s", mon.State)
	}
	return ""
}

// keepOrphan keeps the records of the instance of key published.
func (t *Manager) keepOrphan(key stateKey, reason string) {
	if _, ok := t.orphans[key]; ok {
		return
	}
	shared := make(map[string]struct{})
	addrs := t.addressesOf(key)
	for other := range t.state {
		if other == key {
			continue
		}
		for addr := range t.addressesOf(other) {
			if _, ok := addrs[addr]; ok {
				shared[addr] = struct{}{}
			}
		}
	}
	t.orphans[key] = orphan{since: time.Now(), reason: reason, shared: shared}
	t.log.Infof("keep the records of %s@%s published while %s", key.path, key.node, reason)
}

// endOrphan deletes the records of the orphan instance of key.
func (t *Manager) endOrphan(key stateKey, reason string) {
	if _, ok := t.orphans[key]; !ok {
		return
	}
	delete(t.orphans, key)
	t.log.Infof("delete the records of %s@%s, kept while its node was away: %s", key.path, key.node, reason)
	p, err := naming.ParsePath(key.path)
	if err != nil {
		t.log.Warnf("delete the records of %s@%s: %s", key.path, key.node, err)
		t.setStateRecords(key, nil)
		return
	}
	t.deleteInstanceRecords(p, key.node)
}

// rejoinGracePeriod returns node.rejoin_grace_period, as the node monitor of
// this node reads it.
func (t *Manager) rejoinGracePeriod() time.Duration {
	if cfg := node.ConfigData.GetByNode(t.localhost); cfg != nil && cfg.RejoinGracePeriod > 0 {
		return cfg.RejoinGracePeriod
	}
	return defaultRejoinGracePeriod
}

// expireOrphans ends the orphans of the nodes back, now being the time on the
// clock of this node: the ones of the objects a node back for a sweep
// interval no longer holds, its first data then applied, the configurations
// of its instances with it, and the ones a node back for
// node.rejoin_grace_period has not reported.
func (t *Manager) expireOrphans(now time.Time) {
	rejoin := t.rejoinGracePeriod()
	for key := range t.orphans {
		back, ok := t.nodesBack[key.node]
		if !ok || now.Sub(back) < orphanSweepInterval {
			continue
		}
		p, err := naming.ParsePath(key.path)
		if err != nil {
			continue
		}
		if instance.ConfigData.GetByPathAndNode(p, key.node) == nil {
			t.endOrphan(key, "its node, back, no longer holds the object")
		} else if now.Sub(back) >= rejoin {
			t.endOrphan(key, fmt.Sprintf("its node, back for %s, did not report it", rejoin))
		}
	}
	for nodename := range t.nodesBack {
		if !t.hasOrphansOf(nodename) {
			delete(t.nodesBack, nodename)
		}
	}
}

// hasOrphansOf says whether the node has orphans.
func (t *Manager) hasOrphansOf(nodename string) bool {
	for key := range t.orphans {
		if key.node == nodename {
			return true
		}
	}
	return false
}

// onForgetPeer ends the orphans of a node the cluster forgets: the statuses
// of their instances left the cluster data when the node went away, so the
// drop of its data deletes none of them.
func (t *Manager) onForgetPeer(c *msgbus.ForgetPeer) {
	for key := range t.orphans {
		if key.node == c.Node {
			t.endOrphan(key, "the cluster forgot its node")
		}
	}
	delete(t.nodesBack, c.Node)
}

// endOrphansOfLeftNodes ends the orphans of the nodes no longer in the
// cluster.
func (t *Manager) endOrphansOfLeftNodes() {
	for key := range t.orphans {
		if !slices.Contains(t.clusterConfig.Nodes, key.node) {
			t.endOrphan(key, "its node left the cluster")
		}
	}
}

// onNodeMonitorUpdated records when a node holding orphans is back answering
// its objects: the sweep ends then the orphans of the objects it no longer
// holds, once the configurations of its instances are applied, which its
// monitor state comes before.
func (t *Manager) onNodeMonitorUpdated(c *msgbus.NodeMonitorUpdated) {
	if c.Value.State.IsAwayFromObjects() {
		delete(t.nodesBack, c.Node)
		return
	}
	if _, ok := t.nodesBack[c.Node]; ok || !t.hasOrphansOf(c.Node) {
		return
	}
	t.nodesBack[c.Node] = time.Now()
}

// onInstanceConfigDeleted ends the orphan of an instance its node, answering
// its objects, deleted.
func (t *Manager) onInstanceConfigDeleted(c *msgbus.InstanceConfigDeleted) {
	key := t.stateKey(c.Path, c.Node)
	if _, ok := t.orphans[key]; !ok {
		return
	}
	if mon := node.MonitorData.GetByNode(c.Node); mon == nil || mon.State.IsAwayFromObjects() {
		return
	}
	t.endOrphan(key, "its node deleted the object")
}

// endOrphansReplacedBy ends the orphans an instance reported replaces: the
// other instances of a failover object it serves, and the instances of
// another object holding one of its addresses. The instances of an object
// may share an address by design.
func (t *Manager) endOrphansReplacedBy(p naming.Path, nodename string, value instance.Status) {
	if len(t.orphans) == 0 {
		return
	}
	reporter := t.stateKey(p, nodename)
	if value.Avail.Is(status.Up, status.Warn) {
		if cfg := instance.ConfigData.GetByPathAndNode(p, nodename); cfg != nil && cfg.Topology == topology.Failover {
			for key := range t.orphans {
				if key.path == reporter.path && key.node != nodename {
					t.endOrphan(key, fmt.Sprintf("%s serves the failover object", nodename))
				}
			}
		}
	}
	addrs := t.addressesOf(reporter)
	if len(addrs) == 0 {
		return
	}
	for key, o := range t.orphans {
		if key.path == reporter.path {
			continue
		}
		for addr := range t.addressesOf(key) {
			if _, shared := o.shared[addr]; shared {
				continue
			}
			if _, ok := addrs[addr]; ok {
				t.endOrphan(key, fmt.Sprintf("%s@%s holds its address %s", p, nodename, addr))
				break
			}
		}
	}
}

// addressesOf returns the addresses the A and AAAA records of the instance
// of key publish.
func (t *Manager) addressesOf(key stateKey) map[string]struct{} {
	addrs := make(map[string]struct{})
	for _, record := range t.state[key] {
		if record.Type == "A" || record.Type == "AAAA" {
			addrs[record.Content] = struct{}{}
		}
	}
	return addrs
}

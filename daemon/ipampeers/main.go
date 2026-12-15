// Package ipampeers keeps, on this node, the addresses the other nodes
// report holding in the networks every node draws from.
//
// A draw reads the stores of the nodes alive and the status the cluster
// keeps of the others. The cluster drops the status of a node it stops
// hearing from, at once or after the maintenance grace period of a node
// stopped cleanly, and a node whose daemon restarts knows nothing of the
// others until they speak. What the node not heard from holds stays on its
// interfaces all the same, and a draw blind to it hands its addresses out
// twice.
//
// The records are what this node remembers of every peer, on disk: written
// from the statuses the peers publish, removed when a peer reports it no
// longer holds an address, deletes an object or leaves the cluster, and kept
// when the cluster merely stops hearing from it.
package ipampeers

import (
	"context"
	"maps"
	"sync"
	"time"

	"github.com/opensvc/om3/v3/core/clusternode"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/ipam"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/network"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/hostname"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/pubsub"
)

type (
	Manager struct {
		ctx       context.Context
		cancel    context.CancelFunc
		wg        sync.WaitGroup
		log       *plog.Logger
		sub       *pubsub.Subscription
		subQS     pubsub.QueueSizer
		localhost string

		allocators []*ipam.T

		// records is what the peer directories hold, the addresses by
		// record owner, each the key it is held for: this manager is the
		// only writer of the directories, so a status reporting what they
		// hold already is told from it, with no read of the directories.
		// Every reconcile reads it again from the directories, which
		// catches what was changed behind the manager. Nil when not read:
		// the directories are read then.
		records map[recordOwner]map[string]string
	}

	// recordOwner is the instance the records of a network are of.
	recordOwner struct {
		network string
		node    string
		path    string
	}

	// peerAddrs are the addresses an instance of a peer reports, by
	// network.
	peerAddrs struct {
		node  string
		path  naming.Path
		addrs map[string]map[string]string
	}
)

// reconcileInterval is how often the records are checked against what the
// cluster reports, which catches what an event missed: an object a peer
// deleted while this node was not hearing it says so with no event.
const reconcileInterval = time.Minute

func New(subQS pubsub.QueueSizer) *Manager {
	return &Manager{subQS: subQS}
}

func (t *Manager) Start(parent context.Context) error {
	t.log = plog.NewDefaultLogger().WithPrefix("daemon: ipampeers: ").Attr("pkg", "daemon/ipampeers")
	t.ctx, t.cancel = context.WithCancel(parent)
	t.localhost = hostname.Hostname()
	t.loadAllocators()

	sub := pubsub.SubFromContext(t.ctx, "daemon.ipampeers", t.subQS)
	sub.AddFilter(&msgbus.ClusterConfigUpdated{})
	sub.AddFilter(&msgbus.InstanceStatusUpdated{}, pubsub.Label{"from", "peer"})
	sub.AddFilter(&msgbus.InstanceStatusDeleted{}, pubsub.Label{"from", "peer"})
	sub.Start()
	t.sub = sub

	t.wg.Add(1)
	go func() {
		defer t.wg.Done()
		defer func() {
			if err := t.sub.Stop(); err != nil && t.ctx.Err() == nil {
				t.log.Errorf("subscription stop: %s", err)
			}
		}()
		t.loop()
	}()
	return nil
}

func (t *Manager) Stop() error {
	t.cancel()
	t.wg.Wait()
	return nil
}

func (t *Manager) loop() {
	t.reconcile()
	ticker := time.NewTicker(reconcileInterval)
	defer ticker.Stop()
	for {
		select {
		case <-t.ctx.Done():
			return
		case <-ticker.C:
			t.reconcile()
		case i := <-t.sub.C:
			switch c := i.(type) {
			case *msgbus.ClusterConfigUpdated:
				t.onClusterConfigUpdated(c)
			case *msgbus.InstanceStatusUpdated:
				t.setRecords(c.Node, c.Path, c.Value)
			case *msgbus.InstanceStatusDeleted:
				if !c.PeerDropAt.IsZero() {
					// The cluster stopped hearing from the node, which
					// is what the records outlive.
					continue
				}
				if inMaintenance(c.Node) {
					// A daemon stopping publishes the deletion of the
					// status of each of its instances, which go on running
					// all the same: the object is not deleted.
					continue
				}
				t.setRecords(c.Node, c.Path, instance.Status{})
			}
		}
	}
}

func (t *Manager) loadAllocators() {
	n, err := object.NewNode(object.WithVolatile(true))
	if err != nil {
		t.log.Warnf("load the networks: %s", err)
		return
	}
	t.allocators = network.ClusterWideAllocators(n)
}

func (t *Manager) onClusterConfigUpdated(c *msgbus.ClusterConfigUpdated) {
	if len(c.NetworkChanged) > 0 {
		t.loadAllocators()
		// the records kept are the ones of the previous networks
		t.records = nil
	}
	if len(c.NetworkChanged) > 0 || len(c.NodesRemoved) > 0 {
		t.reconcile()
	}
}

// setRecords makes the records of an object on a peer what its status
// reports.
func (t *Manager) setRecords(nodename string, p naming.Path, st instance.Status) {
	if nodename == t.localhost {
		return
	}
	t.setAddrs(nodename, p, network.InstanceAddrs(t.allocators, p, st))
}

// setAddrs makes the records of an object on a peer the addresses given, by
// network. The directory of a network whose records are known to be these
// addresses already is neither read nor written.
func (t *Manager) setAddrs(nodename string, p naming.Path, addrs map[string]map[string]string) {
	path := p.String()
	for _, i := range t.allocators {
		owner := recordOwner{network: i.Name, node: nodename, path: path}
		if t.holds(owner, addrs[i.Name]) {
			continue
		}
		// SetPeerRecords takes the addresses it finds recorded out of
		// the map it is given
		want := maps.Clone(addrs[i.Name])
		written, removed, err := ipam.SetPeerRecords(ipam.PeerDir(i.Name), nodename, path, addrs[i.Name])
		if err != nil {
			t.log.Warnf("network %s: record the addresses of %s on %s: %s", i.Name, p, nodename, err)
			// what the directory holds is no longer known
			t.records = nil
			continue
		}
		t.keep(owner, want)
		if written > 0 || removed > 0 {
			t.log.Debugf("network %s: %s on %s: %d address(es) recorded, %d removed", i.Name, p, nodename, written, removed)
		}
	}
}

// keep records that the directory of the network of owner now holds addrs
// for it. An address is one file, whoever holds it: the ones written for
// owner are no longer the ones of the instance they were recorded for.
func (t *Manager) keep(owner recordOwner, addrs map[string]string) {
	if t.records == nil {
		return
	}
	for other, held := range t.records {
		if other == owner || other.network != owner.network {
			continue
		}
		for addr := range addrs {
			delete(held, addr)
		}
		if len(held) == 0 {
			delete(t.records, other)
		}
	}
	if len(addrs) == 0 {
		delete(t.records, owner)
	} else {
		t.records[owner] = addrs
	}
}

// holds says the records of owner are known to be addrs, the key of each
// included.
func (t *Manager) holds(owner recordOwner, addrs map[string]string) bool {
	if t.records == nil {
		return false
	}
	return maps.Equal(t.records[owner], addrs)
}

// loadRecords reads what the peer directories hold. The records are not
// known after a directory failed to read: every status is then checked
// against the directories, as before the records were kept.
func (t *Manager) loadRecords() {
	records := make(map[recordOwner]map[string]string)
	for _, i := range t.allocators {
		l, err := ipam.ReadPeerRecords(ipam.PeerDir(i.Name))
		if err != nil {
			t.log.Warnf("network %s: read the peer records: %s", i.Name, err)
			t.records = nil
			return
		}
		for _, record := range l {
			p, ok := ipam.PathOfKey(record.Key)
			if !ok {
				// no status owns it: SetPeerRecords leaves it alone
				continue
			}
			owner := recordOwner{network: i.Name, node: record.Node, path: p.String()}
			if records[owner] == nil {
				records[owner] = make(map[string]string)
			}
			records[owner][record.IP.String()] = record.Key
		}
	}
	t.records = records
}

// reconcile makes the records what the cluster reports of the peers it
// hears from, and drops the ones of the nodes that left the cluster. The
// records of a peer the cluster holds no data of are kept: that is the case
// they are for.
func (t *Manager) reconcile() {
	clusterNodes := make(map[string]bool)
	for _, nodename := range clusternode.Get() {
		clusterNodes[nodename] = true
	}
	// The nodes of the cluster are known once the cluster configuration is
	// read, which a reconcile at startup may come before: no node is taken
	// for one that left meanwhile.
	membersKnown := len(clusterNodes) > 0

	// This node has the data of every peer once it rejoined, which nmon
	// says when it has received it, or when the rejoin grace period ends.
	localStatus := node.StatusData.GetByNode(t.localhost)
	rejoined := localStatus != nil && !localStatus.RejoinedAt.IsZero()
	known := make(map[string]bool)
	reporting := make(map[string]bool)
	// The directories are read once, then the statuses are compared with
	// what they hold: a reconcile used to read every directory once per
	// instance of a peer, and to copy every status. Only the instances
	// whose records differ are kept, their addresses computed under the
	// lock of the statuses, and written after.
	t.loadRecords()
	var changed []peerAddrs
	instance.StatusData.Range(func(p naming.Path, nodename string, st *instance.Status) bool {
		if nodename == t.localhost || st == nil {
			return true
		}
		path := p.String()
		known[nodename+" "+path] = true
		reporting[nodename] = true
		addrs := network.InstanceAddrs(t.allocators, p, *st)
		for _, i := range t.allocators {
			if !t.holds(recordOwner{network: i.Name, node: nodename, path: path}, addrs[i.Name]) {
				changed = append(changed, peerAddrs{node: nodename, path: p, addrs: addrs})
				break
			}
		}
		return true
	})
	for _, e := range changed {
		t.setAddrs(e.node, e.path, e.addrs)
	}
	dropped := 0
	for _, i := range t.allocators {
		n, err := ipam.DropPeerRecords(ipam.PeerDir(i.Name), func(record ipam.PeerRecord) bool {
			if record.Node == t.localhost || (membersKnown && !clusterNodes[record.Node]) {
				return false
			}
			if node.StatusData.GetByNode(record.Node) == nil || inMaintenance(record.Node) {
				// Not heard from, or stopped: what it holds is not what
				// the cluster reports of it.
				return true
			}
			if !rejoined || !reporting[record.Node] {
				// The statuses of the peers are not all read yet, as just
				// after this daemon started: an object not reported yet
				// is no object gone.
				return true
			}
			p, ok := ipam.PathOfKey(record.Key)
			return ok && known[record.Node+" "+p.String()]
		})
		if err != nil {
			t.log.Warnf("network %s: reconcile the peer records: %s", i.Name, err)
		} else if n > 0 {
			t.log.Infof("network %s: %d peer record(s) of addresses no longer held dropped", i.Name, n)
		}
		if err != nil || n > 0 {
			dropped++
		}
	}
	if dropped > 0 {
		// the records kept are no longer what the directories hold
		t.loadRecords()
	}
}

// inMaintenance says the daemon of a node is stopping or stopped cleanly.
func inMaintenance(nodename string) bool {
	mon := node.MonitorData.GetByNode(nodename)
	return mon != nil && mon.State.IsMaintenance()
}

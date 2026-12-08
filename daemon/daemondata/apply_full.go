package daemondata

import (
	"reflect"
	"slices"
	"time"

	"github.com/opensvc/om3/v3/core/hbtype"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/netstatus"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/pool"
	"github.com/opensvc/om3/v3/core/tombstone"
	"github.com/opensvc/om3/v3/daemon/daemonsubsystem"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/pubsub"
)

func (d *data) applyNodeData(msg *hbtype.Msg) error {
	remote := msg.Nodename
	peerLabel := pubsub.Label{"node", remote}
	local := d.localNode
	d.log.Tracef("applyNodeData %s", remote)

	d.clusterData.Cluster.Node[remote] = msg.NodeData
	node.AgentData.Set(remote, msg.NodeData.Agent.DeepCopy())
	d.hbGens[local][remote] = msg.NodeData.Status.Gen[remote]
	d.clusterData.Cluster.Node[local].Status.Gen[remote] = msg.NodeData.Status.Gen[remote]

	d.publisher.Pub(&msgbus.NodeDataUpdated{Node: remote, Value: msg.NodeData}, peerLabel, labelFromPeer)

	d.pubPeerDataChanges(remote)
	return nil
}

func (d *data) refreshPreviousUpdated(peer string) *remoteInfo {
	c := d.clusterData.Cluster.Node[peer]
	result := remoteInfo{
		nodeStatus:        *c.Status.DeepCopy(),
		nodeStats:         *c.Stats.DeepCopy(),
		nodeConfig:        *c.Config.DeepCopy(),
		imonUpdated:       make(map[string]time.Time),
		instConfigUpdated: make(map[string]time.Time),
		instStatusUpdated: make(map[string]time.Time),
		poolStatusUpdated: make(map[string]time.Time),
	}

	result.nmonUpdated = c.Monitor.UpdatedAt

	result.collectorUpdated = c.Daemon.Collector.UpdatedAt
	result.daemondataUpdated = c.Daemon.Daemondata.UpdatedAt
	result.dnsUpdated = c.Daemon.Dns.UpdatedAt
	result.listenerUpdated = c.Daemon.Listener.UpdatedAt
	result.runnerImon = c.Daemon.RunnerImon.UpdatedAt
	result.scheduler = c.Daemon.Scheduler.UpdatedAt

	for p, inst := range c.Instance {
		if inst.Status != nil {
			instUpdated := inst.Status.UpdatedAt
			if inst.Status.FrozenAt.After(instUpdated) {
				instUpdated = inst.Status.FrozenAt
			}
			result.instStatusUpdated[p] = instUpdated
		}
		if inst.Config != nil {
			result.instConfigUpdated[p] = inst.Config.UpdatedAt
		}
		if inst.Monitor != nil {
			imonUpdated := inst.Monitor.StateUpdatedAt
			if inst.Monitor.UpdatedAt.After(imonUpdated) {
				imonUpdated = inst.Monitor.UpdatedAt
			}
			result.imonUpdated[p] = imonUpdated
		}
	}

	for poolName, poolStatus := range c.Pool {
		result.poolStatusUpdated[poolName] = poolStatus.UpdatedAt
	}

	return &result
}

// pubPeerDataChanges propagate peers data changes (node status, node monitor,
// node config, node instances) since last call has new publications.
func (d *data) pubPeerDataChanges(peer string) {
	current := d.refreshPreviousUpdated(peer)
	if current == nil {
		return
	}
	d.pubMsgFromNodeConfigDiffForNode(peer)
	d.pubMsgFromNodeStatusDiffForNode(peer)
	d.pubMsgFromNodeStatsDiffForNode(peer)
	d.pubMsgFromNodeCollectorDiffForNode(peer, current)
	d.pubMsgFromNodeDaemondataDiffForNode(peer, current)
	d.pubMsgFromNodeDnsDiffForNode(peer, current)
	d.pubMsgFromNodeListenerDiffForNode(peer, current)
	d.pubMsgFromNodeRunnerImonDiffForNode(peer, current)
	d.pubMsgFromNodeSchedulerDiffForNode(peer, current)
	d.pubMsgFromNodeMonitorDiffForNode(peer, current)
	// The tombstones before the instances: a config of a version they
	// kill is not fetched on its event.
	d.pubMsgFromNodeTombstoneDiffForNode(peer)
	d.pubMsgFromNodeInstanceDiffForNode(peer, current)
	d.pubMsgFromNodePoolDiffForNode(peer, current)
	d.pubMsgFromNodeNetworkDiffForNode(peer)
	d.previousRemoteInfo[peer] = *current
}

func (d *data) pubMsgFromNodeConfigDiffForNode(peer string) {
	var (
		prevTime         remoteInfo
		nextNode         node.Node
		next, prev       node.Config
		hasNext, hasPrev bool
	)
	if nextNode, hasNext = d.clusterData.Cluster.Node[peer]; hasNext {
		next = nextNode.Config
	}
	prevTime, hasPrev = d.previousRemoteInfo[peer]
	prev = prevTime.nodeConfig
	onUpdate := func() {
		var changed bool
		if !reflect.DeepEqual(prev.Labels, next.Labels) {
			d.publisher.Pub(&msgbus.NodeLabelsUpdated{Node: peer, Value: next.Labels.DeepCopy()},
				pubsub.Label{"node", peer},
				labelFromPeer,
			)
			changed = true
		}
		if changed || !reflect.DeepEqual(prev, next) {
			node.ConfigData.Set(peer, next.DeepCopy())
			d.publisher.Pub(&msgbus.NodeConfigUpdated{Node: peer, Value: *next.DeepCopy()},
				pubsub.Label{"node", peer},
				labelFromPeer,
			)
		}
	}
	onCreate := func() {
		d.publisher.Pub(&msgbus.NodeLabelsUpdated{Node: peer, Value: next.Labels.DeepCopy()},
			pubsub.Label{"node", peer},
			labelFromPeer,
		)
		node.ConfigData.Set(peer, next.DeepCopy())
		d.publisher.Pub(&msgbus.NodeConfigUpdated{Node: peer, Value: *next.DeepCopy()},
			pubsub.Label{"node", peer},
			labelFromPeer,
		)
	}

	switch {
	case hasNext && hasPrev:
		onUpdate()
	case hasNext:
		onCreate()
	}
}

func (d *data) pubMsgFromNodeStatsDiffForNode(peer string) {
	var (
		prevTime         remoteInfo
		nextNode         node.Node
		next, prev       node.Stats
		hasNext, hasPrev bool
	)
	if nextNode, hasNext = d.clusterData.Cluster.Node[peer]; hasNext {
		next = nextNode.Stats
	}
	prevTime, hasPrev = d.previousRemoteInfo[peer]
	prev = prevTime.nodeStats
	onUpdate := func() {
		if !reflect.DeepEqual(prev, next) {
			node.StatsData.Set(peer, next.DeepCopy())
			d.publisher.Pub(&msgbus.NodeStatsUpdated{Node: peer, Value: *next.DeepCopy()},
				pubsub.Label{"node", peer},
				labelFromPeer,
			)
		}
	}
	onCreate := func() {
		node.StatsData.Set(peer, next.DeepCopy())
		d.publisher.Pub(&msgbus.NodeStatsUpdated{Node: peer, Value: *next.DeepCopy()},
			pubsub.Label{"node", peer},
			labelFromPeer,
		)
	}

	switch {
	case hasNext && hasPrev:
		onUpdate()
	case hasNext:
		onCreate()
	}
}

func (d *data) pubMsgFromNodeStatusDiffForNode(peer string) {
	var (
		prevTime         remoteInfo
		nextNode         node.Node
		next, prev       node.Status
		hasNext, hasPrev bool
	)
	if nextNode, hasNext = d.clusterData.Cluster.Node[peer]; hasNext {
		next = nextNode.Status
	}
	prevTime, hasPrev = d.previousRemoteInfo[peer]
	prev = prevTime.nodeStatus
	labels := []pubsub.Label{
		{"node", peer},
		labelFromPeer,
	}
	onUpdate := func() {
		if !reflect.DeepEqual(prev, next) {
			node.StatusData.Set(peer, next.DeepCopy())
			d.publisher.Pub(&msgbus.NodeStatusUpdated{Node: peer, Value: *next.DeepCopy()}, labels...)
		}
	}
	onCreate := func() {
		node.StatusData.Set(peer, next.DeepCopy())
		d.publisher.Pub(&msgbus.NodeStatusUpdated{Node: peer, Value: *next.DeepCopy()}, labels...)
	}

	switch {
	case hasNext && hasPrev:
		onUpdate()
	case hasNext:
		onCreate()
	}
}

func (d *data) pubMsgFromNodeCollectorDiffForNode(peer string, current *remoteInfo) {
	if current == nil {
		return
	}
	prevTimes, hasPrev := d.previousRemoteInfo[peer]
	if !hasPrev || current.collectorUpdated.After(prevTimes.collectorUpdated) {
		dCollector := d.clusterData.Cluster.Node[peer].Daemon.Collector
		daemonsubsystem.DataCollector.Set(peer, dCollector.DeepCopy())
		d.publisher.Pub(&msgbus.DaemonCollectorUpdated{Node: peer, Value: *dCollector.DeepCopy()},
			pubsub.Label{"node", peer},
			labelFromPeer,
		)
		return
	}
}

func (d *data) pubMsgFromNodeDaemondataDiffForNode(peer string, current *remoteInfo) {
	if current == nil {
		return
	}
	prevTimes, hasPrev := d.previousRemoteInfo[peer]
	if !hasPrev || current.daemondataUpdated.After(prevTimes.daemondataUpdated) {
		a := d.clusterData.Cluster.Node[peer].Daemon.Daemondata
		daemonsubsystem.DataDaemondata.Set(peer, a.DeepCopy())
		d.publisher.Pub(&msgbus.DaemonDataUpdated{Node: peer, Value: *a.DeepCopy()},
			pubsub.Label{"node", peer},
			labelFromPeer,
		)
		return
	}
}

func (d *data) pubMsgFromNodeDnsDiffForNode(peer string, current *remoteInfo) {
	if current == nil {
		return
	}
	prevTimes, hasPrev := d.previousRemoteInfo[peer]
	if !hasPrev || current.dnsUpdated.After(prevTimes.dnsUpdated) {
		a := d.clusterData.Cluster.Node[peer].Daemon.Dns
		daemonsubsystem.DataDns.Set(peer, a.DeepCopy())
		d.publisher.Pub(&msgbus.DaemonDnsUpdated{Node: peer, Value: *a.DeepCopy()},
			pubsub.Label{"node", peer},
			labelFromPeer,
		)
		return
	}
}

func (d *data) pubMsgFromNodeListenerDiffForNode(peer string, current *remoteInfo) {
	if current == nil {
		return
	}
	prevTimes, hasPrev := d.previousRemoteInfo[peer]
	if !hasPrev || current.listenerUpdated.After(prevTimes.listenerUpdated) {
		found := d.clusterData.Cluster.Node[peer].Daemon.Listener
		daemonsubsystem.DataListener.Set(peer, found.DeepCopy())
		d.publisher.Pub(&msgbus.DaemonListenerUpdated{Node: peer, Value: *found.DeepCopy()},
			pubsub.Label{"node", peer},
			labelFromPeer,
		)
		return
	}
}

func (d *data) pubMsgFromNodeRunnerImonDiffForNode(peer string, current *remoteInfo) {
	if current == nil {
		return
	}
	prevTimes, hasPrev := d.previousRemoteInfo[peer]
	if !hasPrev || current.runnerImon.After(prevTimes.runnerImon) {
		a := d.clusterData.Cluster.Node[peer].Daemon.RunnerImon
		daemonsubsystem.DataRunnerImon.Set(peer, a.DeepCopy())
		d.publisher.Pub(&msgbus.DaemonRunnerImonUpdated{Node: peer, Value: *a.DeepCopy()},
			pubsub.Label{"node", peer},
			labelFromPeer,
		)
		return
	}
}

func (d *data) pubMsgFromNodeSchedulerDiffForNode(peer string, current *remoteInfo) {
	if current == nil {
		return
	}
	prevTimes, hasPrev := d.previousRemoteInfo[peer]
	if !hasPrev || current.scheduler.After(prevTimes.scheduler) {
		a := d.clusterData.Cluster.Node[peer].Daemon.Scheduler
		daemonsubsystem.DataScheduler.Set(peer, a.DeepCopy())
		d.publisher.Pub(&msgbus.DaemonSchedulerUpdated{Node: peer, Value: *a.DeepCopy()},
			pubsub.Label{"node", peer},
			labelFromPeer,
		)
		return
	}
}

func (d *data) pubMsgFromNodeMonitorDiffForNode(peer string, current *remoteInfo) {
	if current == nil {
		return
	}
	prevTimes, hasPrev := d.previousRemoteInfo[peer]
	if !hasPrev || current.nmonUpdated.After(prevTimes.nmonUpdated) {
		localMonitor := d.clusterData.Cluster.Node[peer].Monitor
		node.MonitorData.Set(peer, localMonitor.DeepCopy())
		d.publisher.Pub(&msgbus.NodeMonitorUpdated{Node: peer, Value: *localMonitor.DeepCopy()},
			pubsub.Label{"node", peer},
			labelFromPeer,
		)
		return
	}
}

// getUpdatedRemoved returns the instances a peer reports that are new or
// changed since the previous read of its data, and the instances held for
// the peer that it no longer reports.
//
// The removed ones are found among the instances held, not among the ones of
// the previous read, which is forgotten on a patch, a ping or a new peer run:
// an instance gone from a peer whose deletion was not seen would otherwise be
// held for good.
func getUpdatedRemoved(toPath map[string]naming.Path, previous, current map[string]time.Time, held []naming.Path) (updates, removes []string) {
	for s, updated := range current {
		if _, ok := toPath[s]; !ok {
			p, err := naming.ParsePath(s)
			if err != nil {
				continue
			}
			toPath[s] = p
		}
		if previousUpdated, ok := previous[s]; !ok {
			// new object
			updates = append(updates, s)
		} else if !updated.Equal(previousUpdated) {
			// update object
			updates = append(updates, s)
		}
	}
	for _, p := range held {
		s := p.String()
		if _, ok := current[s]; !ok {
			toPath[s] = p
			removes = append(removes, s)
		}
	}
	return
}

func (d *data) pubMsgFromNodeInstanceDiffForNode(peer string, current *remoteInfo) {
	var updates, removes []string
	toPath := make(map[string]naming.Path)
	previous, ok := d.previousRemoteInfo[peer]
	if !ok {
		previous = remoteInfo{
			imonUpdated:       make(map[string]time.Time),
			instConfigUpdated: make(map[string]time.Time),
			instStatusUpdated: make(map[string]time.Time),
		}
	}
	updates, removes = getUpdatedRemoved(toPath, previous.instConfigUpdated, current.instConfigUpdated, instance.ConfigData.GetPathsByNode(peer))
	updates = append(updates, d.scopeChanged(peer, toPath, updates, current.instConfigUpdated)...)
	for _, s := range updates {
		if _, ok := previous.instConfigUpdated[s]; !ok {
			// ObjectCreated is published by icfg, before initial
			// InstanceConfigUpdated publication.
			d.publisher.Pub(&msgbus.ObjectCreated{Path: toPath[s], Node: peer},
				pubsub.Label{"namespace", toPath[s].Namespace},
				pubsub.Label{"path", s},
				pubsub.Label{"node", peer},
				labelFromPeer,
			)
		}
		instance.ConfigData.Set(toPath[s], peer, d.clusterData.Cluster.Node[peer].Instance[s].Config.DeepCopy())
		d.publisher.Pub(&msgbus.InstanceConfigUpdated{Path: toPath[s], Node: peer, Value: *d.clusterData.Cluster.Node[peer].Instance[s].Config.DeepCopy()},
			pubsub.Label{"namespace", toPath[s].Namespace},
			pubsub.Label{"path", s},
			pubsub.Label{"node", peer},
			labelFromPeer,
		)
	}
	for _, s := range removes {
		instance.ConfigData.Unset(toPath[s], peer)
		d.publisher.Pub(&msgbus.InstanceConfigDeleted{Path: toPath[s], Node: peer},
			pubsub.Label{"namespace", toPath[s].Namespace},
			pubsub.Label{"path", s},
			pubsub.Label{"node", peer},
			labelFromPeer,
		)
	}

	updates, removes = getUpdatedRemoved(toPath, previous.instStatusUpdated, current.instStatusUpdated, instance.StatusData.GetPathsByNode(peer))
	for _, s := range updates {
		instance.StatusData.Set(toPath[s], peer, d.clusterData.Cluster.Node[peer].Instance[s].Status.DeepCopy())
		d.publisher.Pub(&msgbus.InstanceStatusUpdated{Path: toPath[s], Node: peer, Value: *d.clusterData.Cluster.Node[peer].Instance[s].Status.DeepCopy()},
			pubsub.Label{"namespace", toPath[s].Namespace},
			pubsub.Label{"path", s},
			pubsub.Label{"node", peer},
			labelFromPeer,
		)
	}
	for _, s := range removes {
		instance.StatusData.Unset(toPath[s], peer)
		d.publisher.Pub(&msgbus.InstanceStatusDeleted{Path: toPath[s], Node: peer},
			pubsub.Label{"namespace", toPath[s].Namespace},
			pubsub.Label{"path", s},
			pubsub.Label{"node", peer},
			labelFromPeer,
		)
	}

	updates, removes = getUpdatedRemoved(toPath, previous.imonUpdated, current.imonUpdated, instance.MonitorData.GetPathsByNode(peer))
	for _, s := range updates {
		instance.MonitorData.Set(toPath[s], peer, d.clusterData.Cluster.Node[peer].Instance[s].Monitor.DeepCopy())
		d.publisher.Pub(&msgbus.InstanceMonitorUpdated{Path: toPath[s], Node: peer, Value: *d.clusterData.Cluster.Node[peer].Instance[s].Monitor.DeepCopy()},
			pubsub.Label{"namespace", toPath[s].Namespace},
			pubsub.Label{"path", s},
			pubsub.Label{"node", peer},
			labelFromPeer,
		)
	}
	for _, s := range removes {
		instance.MonitorData.Unset(toPath[s], peer)
		d.publisher.Pub(&msgbus.InstanceMonitorDeleted{Path: toPath[s], Node: peer},
			pubsub.Label{"namespace", toPath[s].Namespace},
			pubsub.Label{"path", s},
			pubsub.Label{"node", peer},
			labelFromPeer,
		)
	}
}

// pubMsgFromNodeTombstoneDiffForNode publishes what changed in the tombstone
// records of a peer, read from its full data: the records it publishes
// against the ones held for it. A record never changes, so a record held is
// the same. A record read from a full data is not trusted: it may be one the
// local node missed while it was down or cut from the peer.
//
// A peer starting or rejoining may not have loaded its records yet: its full
// data then removes none of the records held for it.
func (d *data) pubMsgFromNodeTombstoneDiffForNode(peer string) {
	peerNode := d.clusterData.Cluster.Node[peer]
	records := peerNode.Tombstone
	held := tombstone.Data.GetByNode(peer)
	for id, rec := range records {
		if _, ok := held[id]; ok {
			continue
		}
		tombstone.Data.Set(peer, rec, false)
		d.publisher.Pub(&msgbus.NodeTombstoneUpdated{Node: peer, ID: id, Path: rec.Path, Value: rec},
			tombstoneLabels(peer, rec.Path)...,
		)
	}
	if peerNode.Monitor.State.IsAwayFromObjects() {
		return
	}
	for id, h := range held {
		if _, ok := records[id]; ok {
			continue
		}
		tombstone.Data.Unset(peer, id)
		d.publisher.Pub(&msgbus.NodeTombstoneDeleted{Node: peer, ID: id, Path: h.Path},
			tombstoneLabels(peer, h.Path)...,
		)
	}
}

// tombstoneLabels returns the labels of a tombstone event of a peer.
func tombstoneLabels(peer, path string) []pubsub.Label {
	l := []pubsub.Label{{"node", peer}, labelFromPeer, {"path", path}}
	if p, err := naming.ParsePath(path); err == nil {
		l = append(l, pubsub.Label{"namespace", p.Namespace})
	}
	return l
}

// pubMsgFromNodeNetworkDiffForNode publishes what changed in the statuses of
// the network setups of a peer since the ones held: the ones it reports set
// up again since, by their end, and the ones it no longer reports, as the
// pools are.
func (d *data) pubMsgFromNodeNetworkDiffForNode(peer string) {
	held := make(map[string]time.Time)
	for _, e := range netstatus.StatusData.GetByNode(peer) {
		held[e.Name] = e.Value.AppliedAt
	}
	networks := d.clusterData.Cluster.Node[peer].Network
	for name, st := range networks {
		if appliedAt, ok := held[name]; ok && !st.AppliedAt.After(appliedAt) {
			continue
		}
		netstatus.StatusData.Set(name, peer, st.DeepCopy())
		d.publisher.Pub(&msgbus.NodeNetworkStatusUpdated{Name: name, Node: peer, Value: *st.DeepCopy()},
			pubsub.Label{"node", peer},
			labelFromPeer,
		)
	}
	for name := range held {
		if _, ok := networks[name]; ok {
			continue
		}
		netstatus.StatusData.Unset(name, peer)
		d.publisher.Pub(&msgbus.NodeNetworkStatusDeleted{Name: name, Node: peer},
			pubsub.Label{"node", peer},
			labelFromPeer,
		)
	}
}

// pubMsgFromNodePoolDiffForNode publishes what changed in the pools of a peer
// since the previous time its data was read.
//
// The pools it reports are walked, not the pools it reported before, or a
// pool would have to be seen twice to be known once: nothing is known of a
// peer the first time its data is read, and a peer whose daemon has just
// started reports its pools for the first time. Until the read after that,
// the node was one this one knew no pool of, which reads as a node with no
// room rather than as a node nobody has heard from yet.
//
// The pools held for the peer are walked too, for the ones it no longer
// reports. They are the ones held, not the ones of the previous read, which
// is forgotten on a patch, a ping or a new peer run: a pool removed from a
// peer whose deletion was not seen would otherwise stay listed for good.
func (d *data) pubMsgFromNodePoolDiffForNode(peer string, current *remoteInfo) {
	if current == nil {
		return
	}
	previous, ok := d.previousRemoteInfo[peer]
	if !ok {
		previous = remoteInfo{
			poolStatusUpdated: make(map[string]time.Time),
		}
	}
	pools := d.clusterData.Cluster.Node[peer].Pool
	for poolName, poolStatus := range pools {
		if prevPoolStatusUpdated, ok := previous.poolStatusUpdated[poolName]; ok && !poolStatus.UpdatedAt.After(prevPoolStatusUpdated) {
			continue
		}
		pool.StatusData.Set(poolName, peer, poolStatus.DeepCopy())
		d.publisher.Pub(&msgbus.NodePoolStatusUpdated{Name: poolName, Node: peer, Value: *poolStatus.DeepCopy()},
			pubsub.Label{"node", peer},
			labelFromPeer,
		)
	}
	for _, e := range pool.StatusData.GetByNode(peer) {
		if _, ok := pools[e.Name]; ok {
			continue
		}
		pool.StatusData.Unset(e.Name, peer)
		d.publisher.Pub(&msgbus.NodePoolStatusDeleted{Name: e.Name, Node: peer},
			pubsub.Label{"node", peer},
			labelFromPeer,
		)
	}
}

// scopeChanged returns the instance configs of peer reported with the update
// time held, and another scope than the one held.
//
// A peer evaluates the scope of a config as "{clusternodes}" with the cluster
// nodes it knows: it publishes a new scope for the same file, the same update
// time, once it learns a node joined. The diff of the update times misses it
// when two full messages follow each other, and the node kept the scope
// without the node joining, a config for it then judged foreign.
func (d *data) scopeChanged(peer string, toPath map[string]naming.Path, updates []string, current map[string]time.Time) []string {
	var l []string
	nodeData, ok := d.clusterData.Cluster.Node[peer]
	if !ok {
		return nil
	}
	for s := range current {
		if slices.Contains(updates, s) {
			continue
		}
		inst, ok := nodeData.Instance[s]
		if !ok || inst.Config == nil {
			continue
		}
		held := instance.ConfigData.GetByPathAndNode(toPath[s], peer)
		if held == nil || !held.UpdatedAt.Equal(inst.Config.UpdatedAt) {
			continue
		}
		if !slices.Equal(held.Scope, inst.Config.Scope) {
			l = append(l, s)
		}
	}
	return l
}

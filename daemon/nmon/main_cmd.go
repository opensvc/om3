package nmon

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/opensvc/om3/v3/core/clusternode"
	"github.com/opensvc/om3/v3/core/freeze"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/network"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/daemon/expectstamp"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/errcontext"
	"github.com/opensvc/om3/v3/util/file"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/pubsub"
	"github.com/opensvc/om3/v3/util/toc"
)

var (
	splitActions = map[string]func() error{
		"crash":    toc.Crash,
		"reboot":   toc.Reboot,
		"disabled": func() error { return nil },
	}
)

// onClusterConfigUpdated updates local config and arbitrator status after detected
// local cluster config updates
//
// it updates cluster config cache from event value
// it loads and publish config (some common settings such as node split_action keyword...)
// it updates arbitrators config
// then refresh arbitrator status
// onNetworkObjectChanged sets up the network a network object describes
// again, its configuration changed, or all of them when it is deleted, its
// setup then tearing it down: a network object is set up as a network
// section of the cluster configuration is.
func (t *Manager) onNetworkObjectChanged(p naming.Path) {
	if p.Kind != naming.KindNetwork || p.Namespace != naming.NsSys {
		return
	}
	if !p.Exists() {
		t.log.Infof("reconfigure all networks: %s deleted", p)
		t.requestNetworkSetup(nil, nil, uuid.Nil)
		return
	}
	t.log.Infof("reconfigure networks %s: %s changed", p.Name, p)
	t.requestNetworkSetup([]string{p.Name}, nil, uuid.Nil)
}

func (t *Manager) onClusterConfigUpdated(c *msgbus.ClusterConfigUpdated) {
	t.clusterConfig = c.Value

	if err := t.loadConfigAndPublish(); err != nil {
		t.log.Errorf("load and publish config from cluster config updated event: %s", err)
	}
	t.setArbitratorConfig()

	t.refreshArbitrators()

	// recompute rejoin ticker, perhaps RejoinGracePeriod has been changed
	t.checkRejoinTicker()

	switch {
	case len(c.NetworkChanged) > 0:
		t.onNetworkChanged(c.NetworkChanged)
	case len(c.NodesAdded) > 0 || len(c.NodesRemoved) > 0:
		// The networks reaching the other nodes themselves, routing
		// to their subnets or tunneling to them, reach the nodes of the
		// cluster.
		t.log.Infof("cluster nodes changed: added %v, removed %v", c.NodesAdded, c.NodesRemoved)
		t.onNetworkChanged(nil)
	}
}

func (t *Manager) onNetworkChanged(sectionsChanged []string) {
	var networkNames []string
	for _, change := range sectionsChanged {
		if change == "cni" {
			// if the cni section changed, reconfigure all networks
			networkNames = nil
			break
		}
		networkNames = append(networkNames, strings.TrimPrefix(change, "network#"))
	}
	if len(networkNames) > 0 {
		t.log.Infof("reconfigure networks %s", strings.Join(networkNames, ","))
	} else {
		t.log.Infof("reconfigure all networks")
	}
	t.requestNetworkSetup(networkNames, nil, uuid.Nil)
}

func (t *Manager) onNetLinkUp(c *msgbus.NetLinkUp) {
	// Only handle events for the local node
	if c.Node != t.localhost {
		return
	}

	// Get all network names from node configuration
	n, err := object.NewNode(object.WithLogger(t.log))
	if err != nil {
		t.log.Errorf("allocate Node for network link up: %s", err)
		return
	}

	// Get all networks configured on this node
	networks := network.Networks(n)

	// backendDevNamer is the interface for networks that have a backend device name
	type backendDevNamer interface {
		BackendDevName() string
	}

	// portDevNamer is the interface for networks enslaving devices of the
	// node to their bridge, a device missing at the setup being enslaved
	// once its link comes up.
	type portDevNamer interface {
		PortDevNames() []string
	}

	// Find networks that use this link as their backend device or a port
	var matchingNetworks []string
	for _, nw := range networks {
		// Check if this network implements backendDevNamer
		if backendNamer, ok := nw.(backendDevNamer); ok {
			if backendDevName := backendNamer.BackendDevName(); backendDevName == c.LinkName {
				matchingNetworks = append(matchingNetworks, nw.Name())
				t.log.Infof("netlink up: found network %s using backend device %s", nw.Name(), c.LinkName)
				continue
			}
		}
		if portNamer, ok := nw.(portDevNamer); ok && slices.Contains(portNamer.PortDevNames(), c.LinkName) {
			matchingNetworks = append(matchingNetworks, nw.Name())
			t.log.Infof("netlink up: found network %s using port device %s", nw.Name(), c.LinkName)
		}
	}

	if len(matchingNetworks) > 0 {
		t.log.Infof("netlink up: configuring networks %v for link %s", matchingNetworks, c.LinkName)
		t.requestNetworkSetup(matchingNetworks, nil, uuid.Nil)
	}
}

// publishNetworkPeersUpdated publishes a NetworkPeersUpdated event for each
// network of the node whose peers changed since the last network setup, or
// since the daemon started: a network added, removed, or whose peers differ.
// sigs are the signatures of the peers read after the setup.
func (t *Manager) publishNetworkPeersUpdated(sigs map[string]string) {
	changed := make([]string, 0)
	for name, sig := range sigs {
		if last, ok := t.networkPeersSigs[name]; !ok || last != sig {
			changed = append(changed, name)
		}
	}
	for name := range t.networkPeersSigs {
		if _, ok := sigs[name]; !ok {
			changed = append(changed, name)
		}
	}
	sort.Strings(changed)
	for _, name := range changed {
		t.log.Infof("network %s peers changed", name)
		t.publisher.Pub(&msgbus.NetworkPeersUpdated{Node: t.localhost, Name: name}, t.labelLocalhost, pubsub.Label{"name", name})
	}
	t.networkPeersSigs = sigs
}

func (t *Manager) getNetworkPeersSigs(n *object.Node) map[string]string {
	return networkPeersSigs(n, t.networkPeersSigs, t.log)
}

// networkPeersSigs returns the signature of the peers of each network of
// the node saying its peers. A network whose peers can not be read keeps its
// last signature, from last.
func networkPeersSigs(n *object.Node, last map[string]string, log *plog.Logger) map[string]string {
	sigs := make(map[string]string)
	if n == nil {
		var err error
		if n, err = object.NewNode(object.WithVolatile(true)); err != nil {
			log.Warnf("network peers: %s", err)
			return sigs
		}
	}
	for _, nw := range network.Networks(n) {
		peerer, ok := nw.(network.Peerer)
		if !ok {
			continue
		}
		name := nw.Name()
		peers, err := peerer.Peers()
		if err != nil {
			log.Tracef("network %s peers: %s", name, err)
			if sig, ok := last[name]; ok {
				sigs[name] = sig
			}
			continue
		}
		b, err := json.Marshal(peers)
		if err != nil {
			continue
		}
		sigs[name] = string(b)
	}
	return sigs
}

// onConfigFileUpdated reloads the config parser and emits the updated
// node.Config data in a NodeConfigUpdated event, so other go routine
// can just subscribe to this event to maintain the cache of keywords
// they care about.
func (t *Manager) onConfigFileUpdated(_ *msgbus.ConfigFileUpdated) {
	if err := t.loadConfigAndPublish(); err != nil {
		t.log.Errorf("load and publish config from node config file updated event: %s", err)
		return
	}

	// recompute rejoin ticker, perhaps RejoinGracePeriod has been changed
	t.checkRejoinTicker()
}

// checkRejoinTicker rearms the rejoin grace period timer of a node rejoining,
// for a grace period changed. A node rejoined, waiting for the networks to be
// set up to go idle, has no grace period left to time: rearmed, the timer
// would freeze it once idle.
func (t *Manager) checkRejoinTicker() {
	if t.state.State != node.MonitorStateRejoin || t.idleWanted {
		return
	}
	if left := t.startedAt.Add(t.nodeConfig.RejoinGracePeriod).Sub(time.Now()); left <= 0 {
		t.log.Infof("the new rejoin grace period is already expired")
		t.rejoinTicker.Reset(100 * time.Millisecond)
		return
	} else {
		t.rejoinTicker.Reset(left)
		t.log.Infof("rejoin grace period timer reset to %s", left)
	}
}

func (t *Manager) isStateFailed() bool {
	return strings.HasSuffix(t.state.State.String(), "failed")
}

func (t *Manager) onSetNodeMonitor(c *msgbus.SetNodeMonitor) {
	resetFailedState := func() {
		if c.Value.State == nil && t.isStateFailed() {
			t.log.Tracef("reset failed state")
			t.state.State = node.MonitorStateIdle
		}
	}

	doState := func() error {
		if c.Value.State == nil {
			return nil
		}
		// sanity check the state value
		if _, ok := node.MonitorStateStrings[*c.Value.State]; !ok {
			err := fmt.Errorf("%w %s", node.ErrInvalidState, *c.Value.State)
			t.log.Warnf("%s", err)
			return err
		}

		if t.state.State == *c.Value.State {
			err := fmt.Errorf("%w %s", node.ErrSameState, *c.Value.State)
			t.log.Infof("%s", err)
			return err
		}

		t.log.Infof("set state %s -> %s", t.state.State, *c.Value.State)
		t.change = true
		t.state.State = *c.Value.State
		return nil
	}

	doLocalExpect := func() error {
		if c.Value.LocalExpect == nil {
			return nil
		}
		// sanity check the local expect value
		if _, ok := node.MonitorLocalExpectStrings[*c.Value.LocalExpect]; !ok {
			err := fmt.Errorf("%w %s", node.ErrInvalidLocalExpect, *c.Value.LocalExpect)
			t.log.Warnf("%s", err)
			return err
		}

		if t.state.LocalExpect == *c.Value.LocalExpect {
			err := fmt.Errorf("%w %s", node.ErrSameLocalExpect, *c.Value.LocalExpect)
			t.log.Infof("%s", err)
			return err
		}

		t.log.Infof("set local expect %s -> %s", t.state.LocalExpect, *c.Value.LocalExpect)
		t.change = true
		t.state.LocalExpect = *c.Value.LocalExpect
		resetFailedState()

		return nil
	}

	doGlobalExpect := func() error {
		if c.Value.GlobalExpect == nil {
			return nil
		}
		if _, ok := node.MonitorGlobalExpectStrings[*c.Value.GlobalExpect]; !ok {
			t.log.Warnf("invalid set node monitor local expect: %s", *c.Value.GlobalExpect)
			return nil
		}
		if err := t.dataCompatRefusal(*c.Value.GlobalExpect); err != nil {
			t.log.Infof("%s", err)
			return err
		}
		if *c.Value.GlobalExpect != node.MonitorGlobalExpectAborted {
			for nodename, data := range t.nodeMonitor {
				// A node left out of the orchestration is so whatever
				// it carries, as a down peer the global expect of an
				// earlier one.
				if skipsClusterOrchestration(*c.Value.GlobalExpect, nodename == t.localhost, data.State) {
					continue
				}
				if data.GlobalExpect == *c.Value.GlobalExpect {
					err := fmt.Errorf("%w %s: more recent value %s on node %s", node.ErrInvalidGlobalExpect, *c.Value.GlobalExpect, data.GlobalExpect, nodename)
					t.log.Infof("%s", err)
					return err
				}
				if !data.State.IsRankable() {
					err := fmt.Errorf("%w %s: node %s state is %s", node.ErrInvalidGlobalExpect, *c.Value.GlobalExpect, nodename, data.State)
					t.log.Errorf("%s", err)
					return err
				}
				if data.State.IsDoing() {
					err := fmt.Errorf("%w %s: node %s state is %s", node.ErrInvalidGlobalExpect, *c.Value.GlobalExpect, nodename, data.State)
					t.log.Errorf("%s", err)
					return err
				}
			}
		}

		if *c.Value.GlobalExpect != t.state.GlobalExpect {
			t.log.Infof("set global expect %s -> %s", t.state.GlobalExpect, *c.Value.GlobalExpect)
			t.change = true
			t.state.GlobalExpect = *c.Value.GlobalExpect
			// Stamped after every stamp seen, whatever the skew of the
			// clock of this node with the ones of the peers.
			seen := []time.Time{t.state.GlobalExpectUpdatedAt}
			for _, data := range t.nodeMonitor {
				seen = append(seen, data.GlobalExpectUpdatedAt)
			}
			t.state.GlobalExpectUpdatedAt = expectstamp.Next(time.Now(), seen...)
			resetFailedState()
		}
		return nil
	}

	err := errors.Join(doState(), doLocalExpect(), doGlobalExpect())

	if v, ok := c.Err.(errcontext.ErrCloseSender); ok {
		v.Send(err)
		v.Close()
	}

	if err != nil {
		// Refused, and the id the requester was handed names the refusal:
		// this used to be said for a global expect only, so a local expect
		// request refused, which is what an abort with nothing to abort is,
		// left the id naming nothing and a client waiting on it waiting for
		// the whole of its patience.
		t.publishOrchestrationRefused(c.Value.CandidateOrchestrationID, c.Value.GlobalExpect, err.Error())
	}

	if t.change {
		// The id the requester was handed names this orchestration from here
		// on: on the node monitor the daemons replicate, on the execs this
		// forks, and in the logs.
		t.adoptOrchestration(c.Value.CandidateOrchestrationID)
		t.updateIfChange()
		t.orchestrate()
	} else if err == nil {
		// The request was accepted and changes nothing: the node is already
		// where it asks it to be, which is the usual answer to an abort with
		// nothing to abort. Saying so is what makes the id the requester was
		// handed name something. Left unsaid, the id names an orchestration
		// nobody ever hears of, and a client waiting on it waits for the
		// whole of its patience. This is what the object monitor answers in
		// the same case.
		t.publishOrchestrationRefused(c.Value.CandidateOrchestrationID, c.Value.GlobalExpect,
			fmt.Sprintf("set node monitor request => no changes: %v", c.Value))
	}
}

func (t *Manager) onArbitratorTicker() {
	t.refreshArbitrators()
}

func (t *Manager) onForgetPeer(c *msgbus.ForgetPeer) {
	// normally the NodeMonitorDeleted event handler deletes the
	// nodeMonitor cache entry, but if the node is dropped before
	// we receive any hb from it, no NodeMonitorDeleted is published.
	// A ForgetPeer event is always published though.
	delete(t.nodeMonitor, c.Node)

	delete(t.livePeers, c.Node)

	delete(t.ignoredPeers, c.Node)
	delete(t.ignoredPeerLevels, c.Node)

	delete(t.cacheNodesInfo, c.Node)

	delete(t.hbSecretChecksumByNodename, c.Node)

	t.saveNodesInfo()

	// A peer forgotten is not waited for to end an orchestration.
	t.onOrchestrationEndingCheck()

	var forgetType string
	if !slices.Contains(clusternode.Get(), c.Node) {
		forgetType = "removed"
		t.log.Infof("forget %s peer %s => new live peers: %v", forgetType, c.Node, t.livePeers)
	} else {
		forgetType = "lost"
		t.log.Warnf("forget %s peer %s => new live peers: %v", forgetType, c.Node, t.livePeers)
	}

	t.updateSpeakerAndPublish()

	if len(t.livePeers) > len(t.clusterConfig.Nodes)/2 {
		t.log.Infof("forget %s peer %s, we still have nodes quorum %d > %d", forgetType, c.Node, len(t.livePeers), len(t.clusterConfig.Nodes)/2)
		return
	}
	if !t.clusterConfig.Quorum {
		t.log.Warnf("cluster is split, ignore as cluster.quorum is false")
		return
	}
	if t.frozen {
		t.log.Warnf("cluster is split, ignore as the node is frozen")
		return
	}
	t.log.Warnf("cluster is split, check for arbitrator votes")
	total := len(t.clusterConfig.Nodes) + t.arbitratorTotal()
	arbitratorVotes := t.arbitratorVotes()
	votes := len(t.livePeers) + len(arbitratorVotes)
	livePeers := make([]string, 0)
	for k := range t.livePeers {
		livePeers = append(livePeers, k)
	}
	if votes > total/2 {
		t.log.Warnf("cluster is split, we have quorum: %d+%d out of %d votes (%s + %s)", len(t.livePeers), len(arbitratorVotes), total, livePeers, arbitratorVotes)
		return
	}
	action := t.nodeConfig.SplitAction
	t.log.Warnf("cluster is split, we don't have quorum: %d+%d out of %d votes (%s + %s)", len(t.livePeers), len(arbitratorVotes), total, livePeers, arbitratorVotes)
	t.publisher.Pub(&msgbus.NodeSplitAction{
		Node:            t.localhost,
		Action:          action,
		NodeVotes:       len(t.livePeers),
		ArbitratorVotes: len(arbitratorVotes),
		Voting:          total,
		ProVoters:       len(t.livePeers) + len(arbitratorVotes),
	}, t.labelLocalhost)

	splitAction, ok := splitActions[action]
	if !ok {
		t.log.Errorf("invalid split action %s", action)
		return
	}
	t.log.Warnf("cluster is split, will call split action %s in %s", action, splitActionDelay)
	time.Sleep(splitActionDelay)

	// This log entry will not appear in logs if the split action is crash or reboot, as
	// the logging daemon will not have fdatasync() yet.
	t.log.Warnf("cluster is split, now calling split action %s", action)

	if err := splitAction(); err != nil {
		t.log.Errorf("split action %s failed: %s", action, err)
	}
}

func (t *Manager) onNodeFrozenFileRemoved(_ *msgbus.NodeFrozenFileRemoved) {
	t.frozen = false
	t.nodeStatus.FrozenAt = time.Time{}
	t.nodeStatus.FrozenScope = ""
	t.publisher.Pub(&msgbus.NodeFrozen{Node: t.localhost, Status: t.frozen, FrozenAt: time.Time{}}, t.labelLocalhost)
	t.publishNodeStatus()
	t.orchestrate()
}

func (t *Manager) onNodeFrozenFileUpdated(m *msgbus.NodeFrozenFileUpdated) {
	t.frozen = true
	t.nodeStatus.FrozenAt = m.At
	t.nodeStatus.FrozenScope = nodeFrozenScope()
	t.publisher.Pub(&msgbus.NodeFrozen{Node: t.localhost, Status: t.frozen, FrozenAt: m.At}, t.labelLocalhost)
	t.publishNodeStatus()
	t.orchestrate()
}

func (t *Manager) onNodeMonitorDeleted(c *msgbus.NodeMonitorDeleted) {
	t.log.Tracef("deleted nmon for node %s", c.Node)
	delete(t.nodeMonitor, c.Node)
	t.convergeGlobalExpectFromRemote()
	t.updateIfChange()
	t.orchestrate()
	t.updateIfChange()
	t.onOrchestrationEndingCheck()
}

// onHeartbeatPeerCompatUpdated counts a peer heard as live, whether its data
// is applied or ignored, for being of another data format level: the header
// of its hb messages says it runs, which is what the quorum and the speaker
// count. Not counted, a peer ignored, never applied as restarted at another
// level, would be missing from the votes of the nodes it upgrades along
// with, and a cluster upgraded node by node would split, each side
// speaking.
func (t *Manager) onHeartbeatPeerCompatUpdated(c *msgbus.HeartbeatPeerCompatUpdated) {
	if c.Node == t.localhost {
		return
	}
	t.notePeerCompat(c.Node, c.Value)
	// An upgrade waiting for its turn goes on when a peer is heard at a
	// higher level, and the one this node ran before its daemon restarted
	// ends once its peers all run its level.
	if t.state.GlobalExpect == node.MonitorGlobalExpectUpgraded || t.upgradeFlagEnding != "" {
		t.orchestrate()
		t.updateIfChange()
	}
}

// notePeerCompat records what peer says of its data format level: it is live,
// and ignored or not.
func (t *Manager) notePeerCompat(peer string, v node.PeerCompat) {
	t.addLivePeer(peer)
	if v.IsIgnored {
		if t.ignoredPeers == nil {
			t.ignoredPeers = make(map[string]bool)
		}
		if t.ignoredPeerLevels == nil {
			t.ignoredPeerLevels = make(map[string]uint64)
		}
		t.ignoredPeers[peer] = true
		t.ignoredPeerLevels[peer] = v.DataCompat
	} else {
		delete(t.ignoredPeers, peer)
		delete(t.ignoredPeerLevels, peer)
	}
}

// loadPeerCompat records the data format levels of the peers heard before the
// subscription started, as imon and cstat do: published on a change only, a
// level published before it is not published again. The publications of the
// daemon start are buffered for the subscriptions to come, but the buffer
// is flushed early once full.
func (t *Manager) loadPeerCompat() {
	for _, e := range node.CompatData.GetAll() {
		if e.Node == t.localhost || e.Value == nil {
			continue
		}
		// A node removed while the daemon started may be recorded still:
		// daemondata hears of the removal once the publications of the
		// start are flushed, and forgets it then.
		if !slices.Contains(t.clusterConfig.Nodes, e.Node) {
			continue
		}
		t.notePeerCompat(e.Node, *e.Value)
	}
}

// addLivePeer counts node as a live peer, until it is forgotten.
func (t *Manager) addLivePeer(node string) {
	if _, ok := t.livePeers[node]; ok {
		return
	}
	t.livePeers[node] = true
	t.log.Infof("new peer %s: new live peers: %v", node, t.livePeers)
	t.updateSpeakerAndPublish()
}

func (t *Manager) onPeerNodeMonitorUpdated(c *msgbus.NodeMonitorUpdated) {
	t.log.Tracef("updated nmon from node %s  -> %s", c.Node, c.Value.GlobalExpect)
	t.nodeMonitor[c.Node] = c.Value
	t.addLivePeer(c.Node)
	t.convergeGlobalExpectFromRemote()
	t.updateIfChange()
	t.orchestrate()
	t.updateIfChange()
	t.onOrchestrationEndingCheck()
}

func missingNodes(nodes, joinedNodes []string) []string {
	m := make(map[string]any)
	for _, nodename := range joinedNodes {
		m[nodename] = nil
	}
	l := make([]string, 0)
	for _, nodename := range nodes {
		if _, ok := m[nodename]; !ok {
			l = append(l, nodename)
		}
	}
	return l
}

func (t *Manager) onHeartbeatMessageTypeUpdated(c *msgbus.HeartbeatMessageTypeUpdated) {
	if t.state.State != node.MonitorStateRejoin || t.idleWanted {
		// Not rejoining, or rejoined, waiting for the networks.
		return
	}
	if c.To != "patch" {
		return
	}
	if l := missingNodes(c.Nodes, c.JoinedNodes); len(l) > 0 {
		t.log.Infof("preserve rejoin state, missing nodes %s", l)
		return
	}
	t.rejoinTicker.Stop()
	leftAt := file.ModTime(rawconfig.Paths.LastShutdown)
	t.publisher.Pub(&msgbus.NodeRejoin{
		Nodes:          c.Nodes,
		LastShutdownAt: leftAt,
		IsUpgrading:    os.Getenv("OPENSVC_AGENT_UPGRADE") != "",
	}, t.labelLocalhost)
	t.nodeStatus.LeftAt = leftAt
	t.nodeStatus.RejoinedAt = time.Now()
	_ = os.Unsetenv("OPENSVC_AGENT_UPGRADE")
	t.rejoined()
}

func (t *Manager) onNodeRejoin(c *msgbus.NodeRejoin) {
	if c.IsUpgrading {
		return
	}
	if len(c.Nodes) < 2 {
		// no need to merge frozen on a single node cluster
		return
	}
	if t.state.GlobalExpect == node.MonitorGlobalExpectUnfrozen {
		return
	}
	peerStatus := make(map[string]node.Status)
	for _, peer := range t.clusterConfig.Nodes {
		if peer == t.localhost {
			continue
		}
		if v := node.StatusData.GetByNode(peer); v != nil {
			peerStatus[peer] = *v
		}
	}
	frozenPeers := clusterFreezeMissedBy(peerStatus, c.LastShutdownAt)

	var msg string
	switch len(frozenPeers) {
	case 0:
		// no peer frozen while this daemon was shutdown
		return
	case 1:
		msg = fmt.Sprintf("the cluster was frozen while this daemon was down (peer %s frozen)", frozenPeers[0])
	default:
		msg = fmt.Sprintf("the cluster was frozen while this daemon was down (peers %s frozen)", frozenPeers)
	}

	changed, err := t.nodeFreeze()
	if err != nil {
		t.log.Errorf("%s: freezing local node: %s", msg, err)
	} else if changed {
		t.log.Infof("%s: local node has been frozen", msg)
	} else {
		t.log.Infof("%s: local node is already frozen", msg)
	}
}

// clusterFreezeMissedBy returns the peers frozen by a freeze of the cluster
// after lastShutdownAt, the freeze a node down since then missed and must
// adopt.
//
// Only a freeze of the cluster is adopted. A peer frozen alone, by a drain,
// at boot, at the end of its rejoin grace period, or by an adoption of its
// own, stays the only one frozen.
func clusterFreezeMissedBy(peerStatus map[string]node.Status, lastShutdownAt time.Time) []string {
	var l []string
	for peer, v := range peerStatus {
		if v.FrozenScope != freeze.ScopeCluster {
			continue
		}
		if v.FrozenAt.After(lastShutdownAt) {
			l = append(l, peer)
		}
	}
	sort.Strings(l)
	return l
}

func (t *Manager) onOrchestrate(c cmdOrchestrate) {
	if t.state.State == c.state {
		t.transitionTo(c.newState)
	}
	t.orchestrate()
	// avoid fast loop on bug
	time.Sleep(50 * time.Millisecond)
}

// doTransitionAction performs a state transition based on the outcome of the provided action function.
// The state transitions follow this order: newState -> (successState or errorState) based on the action's result.
func (t *Manager) doTransitionAction(action func() error, newState, successState, errorState node.MonitorState) {
	t.transitionTo(newState)
	if action() != nil {
		t.transitionTo(errorState)
	} else {
		t.transitionTo(successState)
	}
}

func (t *Manager) orchestrateAfterAction(state, nextState node.MonitorState) {
	t.cmdC <- cmdOrchestrate{state: state, newState: nextState}
}

func (t *Manager) transitionTo(newState node.MonitorState) {
	t.change = true
	t.state.State = newState
	t.updateIfChange()
}

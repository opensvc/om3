package nmon

import (
	"fmt"
	"slices"
	"strings"

	"github.com/opensvc/om3/v3/core/agentinfo"
	"github.com/opensvc/om3/v3/core/node"
)

// ignoredPeerList returns the sorted peers this node ignores the data of, for
// being of another data format level.
func (t *Manager) ignoredPeerList() []string {
	l := make([]string, 0, len(t.ignoredPeers))
	for peer := range t.ignoredPeers {
		l = append(l, peer)
	}
	slices.Sort(l)
	return l
}

// dataCompatRefusal returns why a node orchestration is refused, or nil: a
// peer of another data format level ignores the global expect of this node,
// and its node monitor is frozen, so a cluster freeze or thaw would never
// reach it nor end. The upgrade is what brings the nodes back to one level,
// and the abort ends what is running: both are accepted.
func (t *Manager) dataCompatRefusal(ge node.MonitorGlobalExpect) error {
	switch ge {
	case node.MonitorGlobalExpectAborted:
		return nil
	case node.MonitorGlobalExpectUpgraded:
		// A peer of a lower level ignores the global expect of this
		// node: it would never take the upgrade. Upgraded on its own,
		// it is at the level of this node again.
		if peers := t.ignoredPeersBelow(); len(peers) > 0 {
			return fmt.Errorf("%w %s: nodes %s run a lower data format level and would not take it: run om node update pkg on them",
				node.ErrInvalidGlobalExpect, ge, strings.Join(peers, ", "))
		}
		return nil
	}
	peers := t.ignoredPeerList()
	if len(peers) == 0 {
		return nil
	}
	return fmt.Errorf("%w %s: nodes %s run another data format level: upgrade them, or use the node actions on each node",
		node.ErrInvalidGlobalExpect, ge, strings.Join(peers, ", "))
}

// clusterConfigChangeRefusal returns why a join or a leave is refused, or nil:
// the cluster configuration changed here goes to the peers in the data of
// this node, which a peer of another data format level ignores, the nodes
// ending with different cluster nodes.
func (t *Manager) clusterConfigChangeRefusal() error {
	peers := t.ignoredPeerList()
	if len(peers) == 0 {
		return nil
	}
	return fmt.Errorf("nodes %s run another data format level: upgrade them first", strings.Join(peers, ", "))
}

// ignoredPeersBelow returns the sorted peers ignored for running a lower data
// format level than this node.
func (t *Manager) ignoredPeersBelow() []string {
	var l []string
	for peer, level := range t.ignoredPeerLevels {
		if level < agentinfo.DataCompat {
			l = append(l, peer)
		}
	}
	slices.Sort(l)
	return l
}

// ignoredPeersAbove returns the sorted peers ignored for running a higher data
// format level than this node: the peers already upgraded to it.
func (t *Manager) ignoredPeersAbove() []string {
	var l []string
	for peer, level := range t.ignoredPeerLevels {
		if level > agentinfo.DataCompat {
			l = append(l, peer)
		}
	}
	slices.Sort(l)
	return l
}

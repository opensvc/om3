package imon

import (
	"fmt"
	"slices"
	"strings"
)

// dataCompatPause returns why the orchestration of the object is paused, or
// "" when it is not: a node of its scope is a peer of another data format
// level, whose data this node ignores. The instance data of that peer is the
// last applied, frozen, and that peer does not apply the data of this node:
// an orchestration would decide on what the peer ran and would not reach it,
// as a start of what it still runs. The scope decides, not the instance data
// held: a node restarted at another level holds none of its peers.
func (t *Manager) dataCompatPause() string {
	var peers []string
	for _, peer := range t.instConfig.Scope {
		if peer != t.localhost && t.ignoredPeers[peer] {
			peers = append(peers, peer)
		}
	}
	if len(peers) == 0 {
		return ""
	}
	slices.Sort(peers)
	return fmt.Sprintf("the orchestration is paused: node %s runs another data format level", strings.Join(peers, ", "))
}

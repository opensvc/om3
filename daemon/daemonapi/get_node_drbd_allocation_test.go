package daemonapi

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/util/drbd"
)

// A node says what its drbd configuration gives the other nodes, not itself.
func TestDRBDPeerUses(t *testing.T) {
	digest := drbd.Digest{Hosts: map[string]drbd.HostUse{
		"n3": {Minors: []int{8}, Ports: []int{7295}},
		"n1": {Minors: []int{1}, Ports: []int{7289}},
		"n2": {Minors: []int{2, 5}},
	}}
	assert.Equal(t, []api.DRBDNodeUse{
		{Node: "n2", Minors: []int{2, 5}, Ports: []int{}},
		{Node: "n3", Minors: []int{8}, Ports: []int{7295}},
	}, drbdPeerUses(digest, "n1"))
	assert.Equal(t, []api.DRBDNodeUse{}, drbdPeerUses(drbd.Digest{}, "n1"))
}

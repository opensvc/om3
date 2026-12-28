//go:build linux

package resdiskdrbd

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/util/drbd"
)

// A node is asked again for a minor and a port when a peer has the ones it
// allocates in the configuration of another resource of that node, and one
// still allocating them fails the provision.
func TestAllocateWhatThePeersSayIsFree(t *testing.T) {
	first := map[string]api.DRBDAllocation{
		"n1": {Minor: 3, Port: 7289, Peers: &[]api.DRBDNodeUse{{Node: "n2", Minors: []int{3}, Ports: []int{7289}}, {Node: "n3", Minors: []int{8}, Ports: []int{7295}}}},
		"n2": {Minor: 4, Port: 7290, Peers: &[]api.DRBDNodeUse{{Node: "n1", Minors: []int{2}, Ports: []int{7288}}, {Node: "n3", Minors: []int{8, 9}, Ports: []int{7295}}}},
		"n3": {Minor: 8, Port: 7296, Peers: &[]api.DRBDNodeUse{}},
	}
	var asked []string
	get := func(nodename string, use drbd.HostUse) (api.DRBDAllocation, error) {
		if len(use.Minors) == 0 {
			return first[nodename], nil
		}
		asked = append(asked, nodename)
		assert.Equal(t, drbd.HostUse{Minors: []int{8, 9}, Ports: []int{7295}}, use)
		return api.DRBDAllocation{Minor: 10, Port: 7296}, nil
	}
	allocations, err := allocate([]string{"n1", "n2", "n3"}, get)
	require.NoError(t, err)
	assert.Equal(t, []string{"n3"}, asked, "the nodes with no conflict are not asked again")
	assert.Equal(t, 3, allocations["n1"].Minor)
	assert.Equal(t, 4, allocations["n2"].Minor)
	assert.Equal(t, 10, allocations["n3"].Minor)

	_, err = allocate([]string{"n1", "n2", "n3"}, func(nodename string, _ drbd.HostUse) (api.DRBDAllocation, error) {
		return first[nodename], nil
	})
	require.ErrorContains(t, err, "node n3 allocates the drbd minor 8")

	_, err = allocate([]string{"n3"}, func(string, drbd.HostUse) (api.DRBDAllocation, error) {
		return api.DRBDAllocation{Minor: 8}, nil
	})
	require.NoError(t, err, "an agent that does not say what the others use")
}

package commoncmd

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/xconfig"
)

// The network object of a section holds its options as written, the
// subnets allocated to the nodes included, and share = *: a network of the
// cluster configuration is every namespace's. A network object saying the
// same is the one of the section, and one saying other keywords, or a
// narrower share, is not.
func TestNetworkObjectConfig(t *testing.T) {
	cluster, err := xconfig.NewObject("", []byte("[network#backend]\ntype = routed_bridge\nnetwork = 10.100.0.0/16\nmask_per_node = 24\nsubnet@n1 = 10.100.0.0/24\nsubnet@n2 = 10.100.1.0/24\n\n[network#lan1]\ntype = lan\nnetwork = 192.168.10.0/24\n"))
	require.NoError(t, err)
	want := "[DEFAULT]\ntype = routed_bridge\nnetwork = 10.100.0.0/16\nmask_per_node = 24\nsubnet@n1 = 10.100.0.0/24\nsubnet@n2 = 10.100.1.0/24\nshare = *\n"
	assert.Equal(t, want, string(networkObjectConfig(cluster, "network#backend")))

	same, err := xconfig.NewObject("", []byte("[DEFAULT]\nid = 0f1b0a43-8c7e-4c55-9a52-1d8f0a7f1b2c\n"+want[len("[DEFAULT]\n"):]))
	require.NoError(t, err)
	assert.True(t, sameNetworkOptions(same, cluster, "network#backend"), "the id aside")
	narrower, err := xconfig.NewObject("", []byte("[DEFAULT]\ntype = lan\nnetwork = 192.168.10.0/24\nshare = ns1\n"))
	require.NoError(t, err)
	assert.False(t, sameNetworkOptions(narrower, cluster, "network#lan1"), "a narrower share")
	assert.False(t, sameNetworkOptions(same, cluster, "network#lan1"), "other keywords")
}

// Without --networks, the network sections are kept and listed, and the
// cluster is not asked anything.
func TestNetworksAreMigratedOnlyWhenAsked(t *testing.T) {
	cmd := CmdObjectConfigMigrate{}
	assert.NoError(t, cmd.migrateNetworks(nil, []byte("[network#backend]\ntype = bridge\nnetwork = 10.100.0.0/16\n")))
	assert.NoError(t, cmd.migrateNetworks(nil, []byte("[cluster]\nname = c1\n")), "no network section")
}

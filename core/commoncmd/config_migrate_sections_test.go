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
	assert.Equal(t, want, string(networkSectionKind.objectConfig(cluster, "network#backend")))

	same, err := xconfig.NewObject("", []byte("[DEFAULT]\nid = 0f1b0a43-8c7e-4c55-9a52-1d8f0a7f1b2c\n"+want[len("[DEFAULT]\n"):]))
	require.NoError(t, err)
	assert.True(t, networkSectionKind.sameOptions(same, cluster, "network#backend"), "the id aside")
	narrower, err := xconfig.NewObject("", []byte("[DEFAULT]\ntype = lan\nnetwork = 192.168.10.0/24\nshare = ns1\n"))
	require.NoError(t, err)
	assert.False(t, networkSectionKind.sameOptions(narrower, cluster, "network#lan1"), "a narrower share")
	assert.False(t, networkSectionKind.sameOptions(same, cluster, "network#lan1"), "other keywords")
}

// Without --networks, the network sections are kept and listed, and the
// cluster is not asked anything.
func TestNetworksAreMigratedOnlyWhenAsked(t *testing.T) {
	cmd := CmdObjectConfigMigrate{}
	changed, err := cmd.migrateSections(nil, []byte("[network#backend]\ntype = bridge\nnetwork = 10.100.0.0/16\n"), networkSectionKind, false)
	assert.NoError(t, err)
	assert.False(t, changed, "a section listed is not one migrated")
	changed, err = cmd.migrateSections(nil, []byte("[cluster]\nname = c1\n"), networkSectionKind, true)
	assert.NoError(t, err, "no network section")
	assert.False(t, changed, "no network section")
}

// The array object of a section holds its options as written, the keys of
// the secs it names kept as references, and no share: an array is root's.
func TestArrayObjectConfig(t *testing.T) {
	cluster, err := xconfig.NewObject("", []byte("[array#san1]\ntype = freenas\napi = https://san1.example/api/v2.0\nusername = om\npassword = from system/sec/san1 key password\n"))
	require.NoError(t, err)
	assert.Equal(t, "[DEFAULT]\ntype = freenas\napi = https://san1.example/api/v2.0\nusername = om\npassword = from system/sec/san1 key password\n", string(arraySectionKind.objectConfig(cluster, "array#san1")))
}

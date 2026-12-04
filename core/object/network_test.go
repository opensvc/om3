package object

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/testhelper"
	"github.com/opensvc/om3/v3/util/key"
)

// A network object holds the keywords of a network section of the cluster
// configuration in its DEFAULT section, the ones of its type, the subnets the
// nodes allocate scoped to each, and a share.
func TestANetworkObjectHoldsTheKeywordsOfANetworkSection(t *testing.T) {
	env := testhelper.Setup(t)
	env.InstallFile("../../testdata/cluster.conf", "etc/cluster.conf")
	_, err := SetClusterConfig()
	require.NoError(t, err)

	p := naming.Path{Namespace: naming.NsSys, Kind: naming.KindNetwork, Name: "backend"}
	nw, err := NewNetwork(p, WithConfigData([]byte("[DEFAULT]\ntype = routed_bridge\nnetwork = 10.30.0.0/16\nmask_per_node = 24\nsubnet@n1 = 10.30.0.0/24\nshare = *\n")))
	require.NoError(t, err)
	alerts, err := nw.ValidateConfig(context.Background())
	require.NoError(t, err)
	assert.Empty(t, alerts)
	cfg := nw.Config()
	v, err := cfg.EvalAs(key.New("DEFAULT", "subnet"), "n1")
	require.NoError(t, err)
	assert.Equal(t, "10.30.0.0/24", v)
	assert.Equal(t, []string{"*"}, cfg.GetStrings(key.New("DEFAULT", "share")))

	bridge, err := NewNetwork(p, WithConfigData([]byte("[DEFAULT]\ntype = bridge\nnetwork = 10.31.0.0/16\ntunnel = always\n")))
	require.NoError(t, err)
	alerts, err = bridge.ValidateConfig(context.Background())
	require.NoError(t, err)
	assert.NotEmpty(t, alerts, "a keyword of another type")
}

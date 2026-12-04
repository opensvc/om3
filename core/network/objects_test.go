package network_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/keyop"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/network"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/testhelper"
	"github.com/opensvc/om3/v3/util/key"

	_ "github.com/opensvc/om3/v3/drivers/networkbridge"
	_ "github.com/opensvc/om3/v3/drivers/networklo"
)

// The networks of a node are the network objects of the system namespace
// and the network sections of the cluster configuration, an object being
// the network its name names, a section of the same name aside. A network
// object of another namespace is no network: the networks are root's.
func TestTheNetworkObjectsAreNetworks(t *testing.T) {
	env := testhelper.Setup(t)
	env.InstallFile("../../testdata/nodes_info.json", "var/nodes_info.json")
	env.InstallFile("../../testdata/cluster.conf", "etc/cluster.conf")
	_, err := object.SetClusterConfig()
	require.NoError(t, err)
	cluster, err := object.NewCluster()
	require.NoError(t, err)
	require.NoError(t, cluster.Config().Set(
		kop("network#backend.type=bridge"), kop("network#backend.network=10.40.0.0/16"),
		kop("network#front.type=bridge"), kop("network#front.network=10.41.0.0/16"),
	))
	mk := func(p naming.Path, conf string) {
		t.Helper()
		o, err := object.NewNetwork(p, object.WithConfigData([]byte(conf)))
		require.NoError(t, err)
		require.NoError(t, o.Config().Commit())
	}
	mk(naming.Path{Namespace: naming.NsSys, Kind: naming.KindNetwork, Name: "backend"}, "[DEFAULT]\ntype = bridge\nnetwork = 10.50.0.0/16\nshare = *\n")
	mk(naming.Path{Namespace: naming.NsSys, Kind: naming.KindNetwork, Name: "edge"}, "[DEFAULT]\ntype = bridge\nnetwork = 10.51.0.0/16\n")
	mk(naming.Path{Namespace: "ns1", Kind: naming.KindNetwork, Name: "rogue"}, "[DEFAULT]\ntype = bridge\nnetwork = 10.52.0.0/16\n")

	n, err := object.NewNode(object.WithVolatile(true))
	require.NoError(t, err)
	got := make(map[string]network.Networker)
	for _, nw := range network.Networks(n) {
		got[nw.Name()] = nw
	}
	require.Contains(t, got, "backend")
	assert.Equal(t, "10.50.0.0/16", got["backend"].Network(), "the object, not the section")
	assert.Equal(t, "system/network/backend", got["backend"].Path().String())
	assert.Equal(t, key.New("DEFAULT", "subnet"), got["backend"].Key("subnet"))
	assert.Equal(t, "10.41.0.0/16", got["front"].Network(), "a section of no object")
	assert.True(t, got["front"].Path().IsZero())
	assert.Equal(t, key.New("network#front", "subnet"), got["front"].Key("subnet"))
	assert.Contains(t, got, "edge")
	assert.NotContains(t, got, "rogue")
	assert.Contains(t, got, "default", "the implicit network")

	// A network object is named by the namespaces its share admits, the
	// system one always, and a section or an implicit network by every
	// namespace.
	assert.True(t, network.Usable(got["backend"], "ns1"), "share = *")
	assert.False(t, network.Usable(got["edge"], "ns1"), "shared with its namespace alone")
	assert.True(t, network.Usable(got["edge"], naming.NsSys))
	assert.True(t, network.Usable(got["front"], "ns1"))
	assert.True(t, network.Usable(got["default"], "ns1"))
	_, _, err = network.LookupFor("edge", "ns1")
	assert.ErrorIs(t, err, network.ErrNotShared)
	nw, _, err := network.LookupFor("backend", "ns1")
	require.NoError(t, err)
	assert.Equal(t, "backend", nw.Name())
}

func kop(s string) keyop.T {
	return *keyop.Parse(s)
}

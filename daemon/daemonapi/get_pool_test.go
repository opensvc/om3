package daemonapi

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/pool"
	"github.com/opensvc/om3/v3/core/provisioned"
)

// The volumes of each pool are counted once per volume, whatever the number
// of its instances, the volumes of a pool no longer reported included, and
// the objects other than volumes left out.
func TestPoolVolumeCountsCountEachVolumeOnce(t *testing.T) {
	instance.InitData()
	pool.InitData()
	t.Cleanup(func() {
		instance.InitData()
		pool.InitData()
	})
	pool.StatusData.Set("a", "node1", &pool.Status{})
	pool.StatusData.Set("a", "node2", &pool.Status{})
	pool.StatusData.Set("b", "node1", &pool.Status{})
	set := func(s, poolName string, nodenames ...string) {
		p, err := naming.ParsePath(s)
		require.NoError(t, err)
		for _, nodename := range nodenames {
			instance.ConfigData.Set(p, nodename, &instance.Config{Path: p, ActorConfig: &instance.ActorConfig{}, VolConfig: &instance.VolConfig{Pool: poolName}})
		}
	}
	set("ns1/vol/v1", "a", "node1", "node2")
	set("ns1/vol/v2", "a", "node1")
	set("ns1/vol/v3", "b", "node1")
	set("ns1/vol/v4", "gone", "node2")
	set("ns1/svc/s1", "a", "node1")

	assert.Equal(t, map[string]int{"a": 2, "b": 1, "gone": 1}, poolVolumeCounts())
	assert.Len(t, getPoolVolumes(new(string("a"))), 2, "as the volumes of the pool listed")
}

// A volume item names the nodes holding the volume, sorted: those where its
// instance is provisioned, or partly so, not those where it is not, nor the
// nodes holding no status of it. Its fields are read from the instance
// configuration held, which the listing does not change.
func TestPoolVolumeItemsNameTheNodesHoldingTheVolume(t *testing.T) {
	instance.InitData()
	pool.InitData()
	t.Cleanup(func() {
		instance.InitData()
		pool.InitData()
	})
	pool.StatusData.Set("a", "node1", &pool.Status{})
	p := naming.Path{Namespace: "ns1", Kind: naming.KindVol, Name: "v1"}
	child := naming.Path{Namespace: "ns1", Kind: naming.KindSvc, Name: "s1"}
	for _, nodename := range []string{"node1", "node2", "node3", "node4"} {
		instance.ConfigData.Set(p, nodename, &instance.Config{
			Path:        p,
			ActorConfig: &instance.ActorConfig{Children: naming.Relations{naming.Relation(child.String())}},
			VolConfig:   &instance.VolConfig{Pool: "a", Size: 1024, Charges: map[string]int64{"a": 1024}},
		})
	}
	instance.StatusData.Set(p, "node3", &instance.Status{Provisioned: provisioned.True})
	instance.StatusData.Set(p, "node1", &instance.Status{Provisioned: provisioned.Mixed})
	instance.StatusData.Set(p, "node2", &instance.Status{Provisioned: provisioned.False})

	l := getPoolVolumes(nil)
	require.Len(t, l, 1)
	assert.Equal(t, "ns1/vol/v1", l[0].Path)
	assert.Equal(t, []string{"node1", "node3"}, l[0].Nodes)
	assert.Equal(t, []string{"ns1/svc/s1"}, l[0].Children)
	assert.Equal(t, int64(1024), l[0].Size)
	assert.False(t, l[0].IsOrphan)
	require.NotNil(t, l[0].Charges)
	(*l[0].Charges)["a"] = 0
	assert.Equal(t, int64(1024), instance.ConfigData.GetByPathAndNode(p, "node1").VolConfig.Charges["a"], "the listing hands out a copy of the charges")
}

// A volume the nodes say different sizes of, as while a resize reaches them, is
// the largest at each listing, not the one of the node read first.
func TestPoolVolumeIsTheLargestTheNodesSay(t *testing.T) {
	instance.InitData()
	pool.InitData()
	t.Cleanup(func() {
		instance.InitData()
		pool.InitData()
	})
	p := naming.Path{Namespace: "ns1", Kind: naming.KindVol, Name: "v1"}
	for nodename, size := range map[string]int64{"node1": 1, "node2": 2, "node3": 1} {
		instance.ConfigData.Set(p, nodename, &instance.Config{
			Path:        p,
			ActorConfig: &instance.ActorConfig{},
			VolConfig:   &instance.VolConfig{Pool: "a", Size: size, Charges: map[string]int64{"b": size}},
		})
	}
	for range 100 {
		l := getPoolVolumes(nil)
		require.Len(t, l, 1)
		require.Equal(t, int64(2), l[0].Size)
		require.Equal(t, map[string]int64{"b": 2}, *l[0].Charges)
	}
}

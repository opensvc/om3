package daemonapi

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/pool"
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

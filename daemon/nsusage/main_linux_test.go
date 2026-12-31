//go:build linux

package nsusage

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/claim"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/testhelper"

	_ "github.com/opensvc/om3/v3/drivers/networkbridge"
)

// What a namespace holds is counted as its claims count it: a failover object
// once whatever its nodes, a volume by the pool it is of and by the ones it
// charges, and an object no cap limits apart.
func TestNamespaceUsages(t *testing.T) {
	testhelper.Setup(t).InstallFile("../../testdata/nodes_info.json", "var/nodes_info.json")
	instance.InitData()
	t.Cleanup(instance.InitData)
	nscfg := naming.NamespaceConfigPath("test")
	require.NoError(t, os.MkdirAll(filepath.Dir(nscfg.ConfigFile()), 0o755))
	require.NoError(t, os.WriteFile(nscfg.ConfigFile(), []byte(`[claim#1]
type = pool
name = p1
limit = 10g
[claim#2]
type = network
name = n1
limit = 5
[claim#3]
type = cpu
limit = 200%
`), 0o600))
	svc := func(name string, claims map[string]int64, nodes ...string) {
		p := naming.Path{Namespace: "test", Kind: naming.KindSvc, Name: name}
		for _, n := range nodes {
			instance.ConfigData.Set(p, n, &instance.Config{Path: p, ActorConfig: &instance.ActorConfig{Claims: claims}})
		}
	}
	svc("a", map[string]int64{claim.TypeCPU: 500, claim.TypeMemory: 1 << 20}, "dev1n1", "dev1n2")
	svc("b", map[string]int64{claim.TypeCPU: 300, claim.TypeMemory: claim.Unbounded}, "dev1n1")
	vol := naming.Path{Namespace: "test", Kind: naming.KindVol, Name: "v"}
	setVol := func(charges map[string]int64) {
		for _, n := range []string{"dev1n1", "dev1n2"} {
			instance.ConfigData.Set(vol, n, &instance.Config{
				Path:        vol,
				ActorConfig: &instance.ActorConfig{},
				VolConfig:   &instance.VolConfig{Pool: "p1", Size: 1 << 30, Charges: charges},
			})
		}
	}
	setVol(nil)
	instance.ConfigData.Set(nscfg, "dev1n1", &instance.Config{Path: nscfg})

	u := Load("").Get("test")
	assert.Equal(t, 3, u.Objects, "the configuration of the namespace aside")
	assert.Equal(t, map[string]int{"svc": 2, "vol": 1}, u.ObjectsByKind)
	assert.Equal(t, int64(1<<30), u.Pool.Used)
	require.NotNil(t, u.Pool.Limit)
	assert.Equal(t, int64(10<<30), *u.Pool.Limit)
	require.Len(t, u.Network.Items, 1, "a network claimed and not used is said")
	assert.Equal(t, int64(0), u.Network.Items[0].Used)
	assert.Equal(t, 0.8, u.Cpu.Used)
	require.NotNil(t, u.Cpu.Limit)
	assert.Equal(t, 2.0, *u.Cpu.Limit)
	assert.Equal(t, int64(1<<20), u.Memory.Used)
	assert.Equal(t, []string{"test/svc/b"}, u.Memory.Uncapped)
	assert.Equal(t, 1, u.ObjectsUncapped)
	assert.Equal(t, []string{}, u.Cpu.Uncapped, "an empty list, not null")
	assert.Nil(t, u.Memory.Limit)
	assert.Equal(t, api.Status("n/a"), u.Overall, "a cap missing where no limit is claimed is no issue")
	assert.Equal(t, []string{}, u.Issues, "an empty list, not null")
	assert.Equal(t, u, Load("test").Get("test"), "the same read alone")
	assert.Empty(t, Load("other"))

	setVol(map[string]int64{"p2": 1 << 20})
	u = Load("").Get("test")
	require.Len(t, u.Pool.Items, 2)
	assert.Nil(t, u.Pool.Limit, "a pool with no limit leaves the sum with none")

	svc("b", map[string]int64{claim.TypeCPU: claim.Unbounded, claim.TypeMemory: claim.Unbounded}, "dev1n1")
	assert.Equal(t, 1, Load("").Get("test").ObjectsUncapped, "missing both caps, counted once")

	u = Load("test").Get("test")
	assert.Equal(t, api.Status("warn"), u.Overall)
	assert.Equal(t, []string{"cpu: 1 object has no cap, and escapes the limit of 2"}, u.Issues)
	svc("b", map[string]int64{claim.TypeCPU: 1700}, "dev1n1")
	setVol(map[string]int64{"p1": 10 << 30})
	assert.Equal(t, []string{
		"pool p1: 11gi used, over the limit of 10gi",
		"cpu: 2.2 used, over the limit of 2",
	}, Load("test").Get("test").Issues)

	empty := Load("").Get("none")
	assert.Zero(t, empty.Objects)
	assert.NotNil(t, empty.Pool.Items, "an empty list, not null")
}

// An address is counted once whatever the nodes reporting it, on a network
// local to the nodes too, as the claims are enforced: counted by node, a
// namespace would be said over a limit its addresses were granted under.
func TestAnAddressOfSeveralNodesIsOne(t *testing.T) {
	env := testhelper.Setup(t)
	env.InstallFile("../../testdata/nodes_info.json", "var/nodes_info.json")
	instance.InitData()
	t.Cleanup(instance.InitData)
	require.NoError(t, os.WriteFile(filepath.Join(env.Root, "etc/cluster.conf"), []byte(`[cluster]
nodes = dev1n1 dev1n2
[network#n1]
type = bridge
network = 10.99.0.0/24
`), 0o600))
	p := naming.Path{Namespace: "test", Kind: naming.KindSvc, Name: "a"}
	for node, addr := range map[string]string{"dev1n1": "10.99.0.5", "dev1n2": "10.99.0.5", "dev1n3": "10.99.0.6"} {
		instance.StatusData.Set(p, node, &instance.Status{Resources: instance.ResourceStatuses{
			"ip#1": resource.Status{Info: map[string]any{resource.IPAddrInfoKey: addr}},
		}})
	}
	u := Load("test").Get("test")
	require.Len(t, u.Network.Items, 1)
	assert.Equal(t, "n1", u.Network.Items[0].Name)
	assert.Equal(t, int64(2), u.Network.Items[0].Used)
}

// A volume the nodes say different sizes of is counted as the largest, at each
// read, as the claims count it.
func TestAVolumeIsTheLargestTheNodesSay(t *testing.T) {
	testhelper.Setup(t).InstallFile("../../testdata/nodes_info.json", "var/nodes_info.json")
	instance.InitData()
	t.Cleanup(instance.InitData)
	p := naming.Path{Namespace: "test", Kind: naming.KindVol, Name: "v"}
	for node, size := range map[string]int64{"dev1n1": 1, "dev1n2": 2, "dev1n3": 1} {
		instance.ConfigData.Set(p, node, &instance.Config{
			Path:        p,
			ActorConfig: &instance.ActorConfig{},
			VolConfig:   &instance.VolConfig{Pool: "p1", Size: size},
		})
	}
	for range 100 {
		require.Equal(t, int64(2), Load("test").Get("test").Pool.Used)
	}

	instance.ConfigData.Set(p, "dev1n3", &instance.Config{
		Path:        p,
		ActorConfig: &instance.ActorConfig{},
		VolConfig:   &instance.VolConfig{Pool: "p1", Size: 1, Charges: map[string]int64{"p2": 5}},
	})
	for range 100 {
		used := make(map[string]int64)
		for _, item := range Load("test").Get("test").Pool.Items {
			used[item.Name] = item.Used
		}
		require.Equal(t, map[string]int64{"p1": 2, "p2": 5}, used, "the most of each pool")
	}
}

// The limits said are the ones enforced: the first claim of a resource, one with
// no limit included, and the compute claims naming nothing.
func TestTheLimitsAreTheOnesEnforced(t *testing.T) {
	testhelper.Setup(t).InstallFile("../../testdata/nodes_info.json", "var/nodes_info.json")
	instance.InitData()
	t.Cleanup(instance.InitData)
	nscfg := naming.NamespaceConfigPath("test")
	require.NoError(t, os.MkdirAll(filepath.Dir(nscfg.ConfigFile()), 0o755))
	require.NoError(t, os.WriteFile(nscfg.ConfigFile(), []byte(`[claim#1]
type = pool
name = p1
[claim#2]
type = pool
name = p1
limit = 1g
[claim#3]
type = pool
name = p2
limit = 2g
[claim#4]
type = pool
name = p2
limit = 1g
[claim#5]
type = cpu
name = foo
limit = 100%
[claim#6]
type = memory
limit = 1g
`), 0o600))
	u := Load("test").Get("test")
	said := make(map[string]int64)
	for _, item := range u.Pool.Items {
		if item.Limit != nil {
			said[item.Name] = *item.Limit
		}
	}
	assert.Equal(t, map[string]int64{"p2": 2 << 30}, said)
	for _, name := range []string{"p1", "p2"} {
		_, enforced, err := claim.Limit("test", "pool", name)
		require.NoError(t, err)
		_, ok := said[name]
		assert.Equal(t, enforced, ok, name)
	}
	_, enforced, err := claim.ComputeLimit("test", claim.TypeCPU)
	require.NoError(t, err)
	assert.False(t, enforced)
	assert.Nil(t, u.Cpu.Limit)
	require.NotNil(t, u.Memory.Limit)
	assert.Equal(t, int64(1<<30), *u.Memory.Limit)
}

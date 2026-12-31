//go:build linux

package daemonapi

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/claim"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
)

// What a namespace holds is counted as its claims count it: a failover object
// once whatever its nodes, a volume by the pool it is of and by the ones it
// charges, and an object no cap limits apart.
func TestNamespaceUsages(t *testing.T) {
	newNamespaceAPI(t)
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

	u := getNamespaceUsages().get("test")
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

	setVol(map[string]int64{"p2": 1 << 20})
	u = getNamespaceUsages().get("test")
	require.Len(t, u.Pool.Items, 2)
	assert.Nil(t, u.Pool.Limit, "a pool with no limit leaves the sum with none")

	svc("b", map[string]int64{claim.TypeCPU: claim.Unbounded, claim.TypeMemory: claim.Unbounded}, "dev1n1")
	assert.Equal(t, 1, getNamespaceUsages().get("test").ObjectsUncapped, "missing both caps, counted once")

	empty := getNamespaceUsages().get("none")
	assert.Zero(t, empty.Objects)
	assert.NotNil(t, empty.Pool.Items, "an empty list, not null")
}

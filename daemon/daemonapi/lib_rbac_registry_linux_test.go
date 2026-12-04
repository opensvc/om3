//go:build linux

package daemonapi

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/cluster"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/core/xconfig"
	_ "github.com/opensvc/om3/v3/drivers/arrayceph"
	_ "github.com/opensvc/om3/v3/drivers/arrayfreenas"
	_ "github.com/opensvc/om3/v3/drivers/pooldirectory"
	_ "github.com/opensvc/om3/v3/drivers/poolrados"
)

// A container names a registry of its namespace freely, and one of another
// namespace when its share admits the namespace of the object. A reference
// written before is not judged again.
func TestRegistryReferences(t *testing.T) {
	knownNodes(t)
	saved := registryShared
	t.Cleanup(func() { registryShared = saved })
	registryShared = func(registry naming.Path, namespace string) bool {
		return registry.String() == "system/registry/mirror" && namespace == "test"
	}
	p, _ := naming.ParsePath("test/svc/foo")
	conf := func(registry string) string {
		return netNode + "[container#1]\ntype = docker\nimage = alpine\nregistry = " + registry + "\n"
	}
	check := func(from, to string) []error {
		if from == "" {
			return registryRbac(p, nil, configOf(t, to))
		}
		return registryRbac(p, configOf(t, from), configOf(t, to))
	}
	assert.Empty(t, check("", conf("./registry/corp")))
	assert.Empty(t, check("", conf("test/registry/corp")))
	assert.Empty(t, check("", conf("system/registry/mirror")))
	errs := check("", conf("prod/registry/corp"))
	if assert.Len(t, errs, 1) {
		assert.ErrorContains(t, errs[0], "the registry prod/registry/corp does not share with the test namespace")
	}
	assert.Empty(t, check(conf("prod/registry/corp"), conf("prod/registry/corp")), "written before")
	assert.Empty(t, check("", conf(".//corp")))
	assert.Empty(t, check("", conf("system//mirror")))
	errs = check("", conf("prod//corp"))
	if assert.Len(t, errs, 1, "the kind implied, judged as the path") {
		assert.ErrorContains(t, errs[0], "the registry prod/registry/corp does not share with the test namespace")
	}

	// The store object of a sync is judged the same way.
	registryShared = func(p naming.Path, namespace string) bool {
		return p.String() == "system/store/main" && namespace == "test"
	}
	sync := func(store string) string {
		return netNode + "[sync#1]\ntype = store\nstore = " + store + "\n"
	}
	assert.Empty(t, check("", sync("./store/remote")))
	assert.Empty(t, check("", sync("system/store/main")))
	assert.Empty(t, check("", sync("from ./sec/stores store#remote")), "a store of a sec is judged by the datastore rules")
	errs = check("", sync("prod/store/remote"))
	if assert.Len(t, errs, 1) {
		assert.ErrorContains(t, errs[0], "the store prod/store/remote does not share with the test namespace")
	}
	assert.Empty(t, check("", sync("system//main")))
	errs = check("", sync("prod//remote"))
	if assert.Len(t, errs, 1, "the kind implied, judged as the path") {
		assert.ErrorContains(t, errs[0], "the store prod/store/remote does not share with the test namespace")
	}

	// A bare name is the store the cluster offers: the system/store/<name>
	// object, judged on its share, or a store of the cluster configuration,
	// which every namespace uses, while no such object exists.
	savedExists := refExists
	t.Cleanup(func() { refExists = savedExists })
	refExists = func(p naming.Path) bool {
		return p.String() == "system/store/main" || p.String() == "system/store/priv"
	}
	assert.Empty(t, check("", sync("main")))
	assert.Empty(t, check("", sync("legacy")), "a store of the cluster configuration")
	errs = check("", sync("priv"))
	if assert.Len(t, errs, 1) {
		assert.ErrorContains(t, errs[0], "the store system/store/priv does not share with the test namespace")
	}

	assert.Error(t, systemRegistryRbac(naming.Path{Namespace: "system", Kind: naming.KindStore, Name: "main"}))
	assert.Error(t, systemRegistryRbac(naming.Path{Namespace: "system", Kind: naming.KindRegistry, Name: "mirror"}))
	assert.NoError(t, systemRegistryRbac(naming.Path{Namespace: "test", Kind: naming.KindRegistry, Name: "corp"}))
	assert.NoError(t, systemRegistryRbac(naming.Path{Namespace: "system", Kind: naming.KindSec, Name: "x"}))
	assert.Error(t, systemRegistryRbac(naming.Path{Namespace: "system", Kind: naming.KindNetwork, Name: "backend"}), "a network is root's")
	// An array object is sec-like, its keys encrypted with the secret of
	// the cluster, whose configuration the other tests find as they left
	// it.
	if cluster.ConfigData.IsSet() {
		prev := cluster.ConfigData.Get()
		t.Cleanup(func() { cluster.ConfigData.Set(prev) })
	} else {
		t.Cleanup(cluster.InitData)
	}
	require.NoError(t, os.WriteFile(filepath.Join(rawconfig.Paths.Etc, "cluster.conf"), []byte("[cluster]\nname = c1\nsecret = 0123456789abcdef0123456789abcdef\n"), 0o600))
	_, err := object.SetClusterConfig()
	require.NoError(t, err)
	objectCfg := func(p naming.Path, conf string) *xconfig.T {
		o, err := object.New(p, object.WithConfigData([]byte(conf)), object.WithVolatile(true))
		require.NoError(t, err)
		return o.(object.Configurer).Config()
	}
	none, err := xconfig.NewObject("", []byte(""))
	require.NoError(t, err)
	assert.NoError(t, networkNamespaceRbac(naming.Path{Namespace: "system", Kind: naming.KindNetwork, Name: "backend"}, none))
	assert.ErrorContains(t, networkNamespaceRbac(naming.Path{Namespace: "ns1", Kind: naming.KindNetwork, Name: "backend"}, none), "a network is an object of the system namespace")
	for _, kind := range []naming.Kind{naming.KindArray, naming.KindPool} {
		assert.Error(t, systemRegistryRbac(naming.Path{Namespace: "system", Kind: kind, Name: "san1"}), "%s of the system namespace is root's", kind)
		assert.NoError(t, systemRegistryRbac(naming.Path{Namespace: "ns1", Kind: kind, Name: "san1"}), "%s of a namespace is its administrator's", kind)
		p := naming.Path{Namespace: "system", Kind: kind, Name: "san1"}
		assert.NoError(t, networkNamespaceRbac(p, objectCfg(p, "[DEFAULT]\ntype = freenas\n")))
	}

	// Outside the system namespace, the types of a namespaced driver alone.
	ns1 := func(kind naming.Kind) naming.Path { return naming.Path{Namespace: "ns1", Kind: kind, Name: "san1"} }
	assert.ErrorContains(t, networkNamespaceRbac(ns1(naming.KindArray), objectCfg(ns1(naming.KindArray), "[DEFAULT]\ntype = freenas\n")), "a freenas array is an object of the system namespace, as system/array/san1: a namespace has the types ceph")
	assert.NoError(t, networkNamespaceRbac(ns1(naming.KindArray), objectCfg(ns1(naming.KindArray), "[DEFAULT]\ntype = ceph\n")))
	assert.ErrorContains(t, networkNamespaceRbac(ns1(naming.KindPool), objectCfg(ns1(naming.KindPool), "[DEFAULT]\ntype = directory\n")), "a directory pool is an object of the system namespace")
	assert.ErrorContains(t, networkNamespaceRbac(ns1(naming.KindPool), objectCfg(ns1(naming.KindPool), "[DEFAULT]\ntype = rados\nrbd_pool = rbd\n")), "a rados pool of a namespace rests on a ceph array")
	assert.NoError(t, networkNamespaceRbac(ns1(naming.KindPool), objectCfg(ns1(naming.KindPool), "[DEFAULT]\ntype = rados\nrbd_pool = rbd\narray = ./array/ceph1\n")))

	// A switch is root's, in the system namespace alone: no switch driver
	// is one of a namespace.
	sw := naming.Path{Namespace: "system", Kind: naming.KindSwitch, Name: "sansw1"}
	assert.Error(t, systemRegistryRbac(sw), "a switch of the system namespace is root's")
	assert.NoError(t, networkNamespaceRbac(sw, objectCfg(sw, "[DEFAULT]\ntype = brocade\n")))
	assert.ErrorContains(t, networkNamespaceRbac(ns1(naming.KindSwitch), objectCfg(ns1(naming.KindSwitch), "[DEFAULT]\ntype = brocade\n")), "a brocade switch is an object of the system namespace, as system/switch/san1: no type is one of a namespace")
}

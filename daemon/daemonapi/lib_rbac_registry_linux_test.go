//go:build linux

package daemonapi

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/opensvc/om3/v3/core/naming"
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
	assert.NoError(t, networkNamespaceRbac(naming.Path{Namespace: "system", Kind: naming.KindNetwork, Name: "backend"}))
	assert.ErrorContains(t, networkNamespaceRbac(naming.Path{Namespace: "ns1", Kind: naming.KindNetwork, Name: "backend"}), "a network is an object of the system namespace")
	for _, kind := range []naming.Kind{naming.KindArray, naming.KindPool} {
		assert.Error(t, systemRegistryRbac(naming.Path{Namespace: "system", Kind: kind, Name: "san1"}), "%s is root's", kind)
		assert.NoError(t, networkNamespaceRbac(naming.Path{Namespace: "system", Kind: kind, Name: "san1"}))
		assert.ErrorContains(t, networkNamespaceRbac(naming.Path{Namespace: "ns1", Kind: kind, Name: "san1"}), "is an object of the system namespace, as system/"+kind.String()+"/san1")
	}
}

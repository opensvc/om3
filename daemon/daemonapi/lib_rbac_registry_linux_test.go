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

	assert.Error(t, systemRegistryRbac(naming.Path{Namespace: "system", Kind: naming.KindRegistry, Name: "mirror"}))
	assert.NoError(t, systemRegistryRbac(naming.Path{Namespace: "test", Kind: naming.KindRegistry, Name: "corp"}))
	assert.NoError(t, systemRegistryRbac(naming.Path{Namespace: "system", Kind: naming.KindSec, Name: "x"}))
}

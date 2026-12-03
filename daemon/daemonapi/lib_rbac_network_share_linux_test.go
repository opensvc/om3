//go:build linux

package daemonapi

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/network"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/util/key"
)

// objectNetwork is a network object of the system namespace sharing with
// the namespaces of its share.
type objectNetwork struct {
	network.Networker
	name string
	cfg  *xconfig.T
}

func (t objectNetwork) Path() naming.Path {
	return naming.Path{Namespace: naming.NsSys, Kind: naming.KindNetwork, Name: t.name}
}
func (t objectNetwork) Config() *xconfig.T       { return t.cfg }
func (t objectNetwork) Key(option string) key.T { return key.New("DEFAULT", option) }

// A resource names a network object whose share admits the namespace of
// its object, a network of the cluster configuration, or one it named
// before. A network object not sharing with the namespace is refused, the
// write naming it on a node included.
func TestANetworkIsNamedWhereItsShareAdmits(t *testing.T) {
	knownNodes(t)
	prev := lookupNetwork
	t.Cleanup(func() { lookupNetwork = prev })
	cfgOf := func(name, conf string) *xconfig.T {
		o, err := object.NewNetwork(naming.Path{Namespace: naming.NsSys, Kind: naming.KindNetwork, Name: name}, object.WithConfigData([]byte(conf)), object.WithVolatile(true))
		require.NoError(t, err)
		return o.Config()
	}
	shared := cfgOf("backend", "[DEFAULT]\ntype = bridge\nshare = *\n")
	private := cfgOf("edge", "[DEFAULT]\ntype = bridge\n")
	lookupNetwork = func(name string) (network.Networker, error) {
		switch name {
		case "backend":
			return objectNetwork{name: name, cfg: shared}, nil
		case "edge":
			return objectNetwork{name: name, cfg: private}, nil
		case "default":
			return fakeNetwork{typ: "bridge"}, nil
		}
		return nil, nil
	}
	p, _ := naming.ParsePath("test/svc/foo")
	check := func(from, to string) []error {
		if from == "" {
			return networkShareRbac(p, nil, configOf(t, to))
		}
		return networkShareRbac(p, configOf(t, from), configOf(t, to))
	}
	ip := func(nw string) string {
		return netNode + "[ip#1]\ntype = cni\nnetns = container#1\nnetwork = " + nw + "\n"
	}
	assert.Empty(t, check("", ip("backend")))
	assert.Empty(t, check("", ip("default")))
	assert.Empty(t, check("", ip("nope")), "the driver refuses a name of no network")
	errs := check("", ip("edge"))
	if assert.Len(t, errs, 1) {
		assert.ErrorContains(t, errs[0], "the network edge, system/network/edge, does not share with the test namespace")
	}
	assert.Empty(t, check(ip("edge"), ip("edge")), "named before")
	errs = check("", netNode+"[ip#1]\ntype = cni\nnetns = container#1\nnetwork = backend\nnetwork@node1 = edge\n")
	assert.Len(t, errs, 1, "the network a node evaluates")

	kvm := netNode + "[container#1]\ntype = kvm\nnetwork = backend edge\n"
	assert.Len(t, check("", kvm), 1, "a vm joining several networks")
}
